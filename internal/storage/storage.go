// Package storage persists snapshots, inferred sales and the item cache in
// a single SQLite file.
//
// Only the latest snapshot per house is kept, as one compressed blob: it is
// all the sales detector needs, and keeping every hourly dump would grow the
// database by gigabytes a week. Sales are stored as small aggregated rows.
package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, no cgo needed

	"github.com/Severino/wow-forever-arbitrage/internal/catalog"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
)

const schema = `
CREATE TABLE IF NOT EXISTS snapshots (
	house_id INTEGER PRIMARY KEY,
	faction  INTEGER NOT NULL,
	taken_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS observations (
	house_id INTEGER NOT NULL,
	from_at  INTEGER NOT NULL,
	to_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS observations_to_at ON observations (to_at);
CREATE TABLE IF NOT EXISTS snapshot_listings (
	house_id INTEGER PRIMARY KEY,
	data     BLOB    NOT NULL
);
CREATE TABLE IF NOT EXISTS sales (
	house_id    INTEGER NOT NULL,
	item_id     INTEGER NOT NULL,
	units       INTEGER NOT NULL,
	observed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sales_observed_at ON sales (observed_at);
CREATE TABLE IF NOT EXISTS items (
	item_id      INTEGER NOT NULL,
	locale       TEXT    NOT NULL,
	name         TEXT    NOT NULL,
	vendor_price INTEGER NOT NULL,
	found        INTEGER NOT NULL,
	checked_at   INTEGER NOT NULL,
	PRIMARY KEY (item_id, locale)
);
`

// migrateRowListings drops the per-row listings table of version 1. Its
// snapshots are discarded too; the next collection starts afresh.
const migrateRowListings = `
DELETE FROM snapshots WHERE house_id NOT IN (SELECT house_id FROM snapshot_listings);
DROP TABLE listings;
`

// sqliteMaxVariables stays below SQLite's limit on bound parameters.
const sqliteMaxVariables = 900

// Store is the SQLite-backed repository.
type Store struct {
	db *sql.DB
}

// Open opens (and if needed creates) the database at path. Use ":memory:"
// for an in-memory database.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite allows one writer; also keeps :memory: shared
	// The classic rollback journal instead of WAL: WAL needs shared memory,
	// which does not work reliably on network file systems and Docker
	// Desktop bind mounts. busy_timeout lets a reader wait for a running
	// collection instead of failing.
	for _, stmt := range []string{"PRAGMA journal_mode=DELETE", "PRAGMA busy_timeout=60000", schema} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("initialise database: %w", err)
		}
	}
	var legacy int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'listings'`).Scan(&legacy); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialise database: %w", err)
	}
	if legacy > 0 {
		if _, err := db.Exec(migrateRowListings); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate database: %w", err)
		}
		db.Exec("VACUUM") // give the space of the old rows back; best effort
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// ReplaceSnapshot stores snap as the latest snapshot of its house and, if
// given, the observation made against the previous snapshot, in one
// transaction.
func (s *Store) ReplaceSnapshot(ctx context.Context, snap market.Snapshot, obs *sales.Observation) error {
	data, err := encodeListings(snap.Listings)
	if err != nil {
		return fmt.Errorf("encode snapshot %d: %w", snap.House.ID, err)
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO snapshot_listings (house_id, data) VALUES (?, ?)
			ON CONFLICT (house_id) DO UPDATE SET data = excluded.data`, snap.House.ID, data); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO snapshots (house_id, faction, taken_at) VALUES (?, ?, ?)
			ON CONFLICT (house_id) DO UPDATE SET faction = excluded.faction, taken_at = excluded.taken_at`,
			snap.House.ID, int(snap.House.Faction), snap.TakenAt.Unix()); err != nil {
			return err
		}
		if obs == nil {
			return nil
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO observations (house_id, from_at, to_at) VALUES (?, ?, ?)`,
			obs.HouseID, obs.From.Unix(), obs.To.Unix()); err != nil {
			return err
		}
		for _, sale := range obs.Sales {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sales (house_id, item_id, units, observed_at) VALUES (?, ?, ?, ?)`,
				sale.HouseID, sale.ItemID, sale.Units, sale.ObservedAt.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

// LatestSnapshot returns the stored snapshot of a house. ok is false when
// the house was never collected.
func (s *Store) LatestSnapshot(ctx context.Context, house market.House) (snap market.Snapshot, ok bool, err error) {
	var taken int64
	err = s.db.QueryRowContext(ctx, `SELECT taken_at FROM snapshots WHERE house_id = ?`, house.ID).Scan(&taken)
	if err == sql.ErrNoRows {
		return market.Snapshot{}, false, nil
	}
	if err != nil {
		return market.Snapshot{}, false, fmt.Errorf("load snapshot %d: %w", house.ID, err)
	}

	var data []byte
	err = s.db.QueryRowContext(ctx, `SELECT data FROM snapshot_listings WHERE house_id = ?`, house.ID).Scan(&data)
	if err == sql.ErrNoRows {
		return market.Snapshot{House: house, TakenAt: time.Unix(taken, 0).UTC()}, true, nil
	}
	if err != nil {
		return market.Snapshot{}, false, fmt.Errorf("load listings %d: %w", house.ID, err)
	}
	listings, err := decodeListings(data)
	if err != nil {
		return market.Snapshot{}, false, fmt.Errorf("load listings %d: %w", house.ID, err)
	}
	return market.Snapshot{House: house, TakenAt: time.Unix(taken, 0).UTC(), Listings: listings}, true, nil
}

// Observed returns, per house, how much observed time lies after since.
func (s *Store) Observed(ctx context.Context, since time.Time) ([]sales.Observed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT o.house_id, s.faction, SUM(o.to_at - MAX(o.from_at, ?1))
		FROM observations o JOIN snapshots s ON s.house_id = o.house_id
		WHERE o.to_at > ?1 GROUP BY o.house_id, s.faction ORDER BY o.house_id`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("load observations: %w", err)
	}
	defer rows.Close()
	var result []sales.Observed
	for rows.Next() {
		var o sales.Observed
		var faction int
		var seconds int64
		if err := rows.Scan(&o.House.ID, &faction, &seconds); err != nil {
			return nil, err
		}
		o.House.Faction = market.Faction(faction)
		o.Duration = time.Duration(seconds) * time.Second
		result = append(result, o)
	}
	return result, rows.Err()
}

// SalesSince sums the units sold per house and item since a point in time.
func (s *Store) SalesSince(ctx context.Context, since time.Time) ([]sales.Total, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT house_id, item_id, SUM(units) FROM sales
		WHERE observed_at > ? GROUP BY house_id, item_id ORDER BY house_id, item_id`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("load sales: %w", err)
	}
	defer rows.Close()
	var result []sales.Total
	for rows.Next() {
		var t sales.Total
		if err := rows.Scan(&t.HouseID, &t.ItemID, &t.Units); err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}

// PruneHistory deletes sales and observations that ended before a point
// in time.
func (s *Store) PruneHistory(ctx context.Context, before time.Time) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sales WHERE observed_at <= ?`, before.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM observations WHERE to_at <= ?`, before.Unix())
		return err
	})
}

// Items implements catalog.Cache.
func (s *Store) Items(ctx context.Context, ids []int, locale string) (map[int]catalog.Entry, error) {
	result := make(map[int]catalog.Entry, len(ids))
	for start := 0; start < len(ids); start += sqliteMaxVariables {
		chunk := ids[start:min(start+sqliteMaxVariables, len(ids))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, locale)
		for _, id := range chunk {
			args = append(args, id)
		}
		query := `SELECT item_id, name, vendor_price, found, checked_at FROM items
			WHERE locale = ? AND item_id IN (?` + strings.Repeat(",?", len(chunk)-1) + `)`
		if err := s.scanItems(ctx, query, args, result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *Store) scanItems(ctx context.Context, query string, args []any, into map[int]catalog.Entry) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("load items: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e catalog.Entry
		var price, checked int64
		if err := rows.Scan(&e.Item.ID, &e.Item.Name, &price, &e.Found, &checked); err != nil {
			return err
		}
		e.Item.VendorPrice = market.Money(price)
		e.CheckedAt = time.Unix(checked, 0).UTC()
		into[e.Item.ID] = e
	}
	return rows.Err()
}

// SaveItems implements catalog.Cache.
func (s *Store) SaveItems(ctx context.Context, entries []catalog.Entry, locale string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, e := range entries {
			if _, err := tx.ExecContext(ctx, `INSERT INTO items (item_id, locale, name, vendor_price, found, checked_at)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT (item_id, locale) DO UPDATE SET
					name = excluded.name, vendor_price = excluded.vendor_price,
					found = excluded.found, checked_at = excluded.checked_at`,
				e.Item.ID, locale, e.Item.Name, int64(e.Item.VendorPrice), e.Found, e.CheckedAt.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return fmt.Errorf("storage: %w", err)
	}
	return tx.Commit()
}
