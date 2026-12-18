package storage

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

func TestCodecRoundTrip(t *testing.T) {
	in := []market.Listing{
		{AuctionID: 1 << 40, ItemID: 2589, UnitPrice: 123456789, Quantity: 200, TimeLeft: market.VeryLong},
		{AuctionID: 7, ItemID: 1, UnitPrice: 1, Quantity: 1, TimeLeft: market.Short},
	}
	data, err := encodeListings(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeListings(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) || out[0] != in[0] || out[1] != in[1] {
		t.Errorf("round trip = %+v", out)
	}
	empty, _ := encodeListings(nil)
	if out, err := decodeListings(empty); err != nil || len(out) != 0 {
		t.Errorf("empty round trip = %v, %v", out, err)
	}
}

func TestCodecRejectsBadData(t *testing.T) {
	var many []market.Listing
	for i := 0; i < 5000; i++ {
		many = append(many, market.Listing{AuctionID: int64(i), ItemID: i % 97, UnitPrice: market.Money(i * 31), Quantity: 1})
	}
	data, _ := encodeListings(many)
	for name, bad := range map[string][]byte{
		"empty":     nil,
		"version":   append([]byte{99}, data[1:]...),
		"not gzip":  {codecVersion, 1, 2, 3},
		"truncated": data[:len(data)/2],
	} {
		if _, err := decodeListings(bad); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestMigratesLegacyListingsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE snapshots (house_id INTEGER PRIMARY KEY, faction INTEGER NOT NULL, taken_at INTEGER NOT NULL)`,
		`CREATE TABLE listings (house_id INTEGER, auction_id INTEGER, item_id INTEGER, unit_price INTEGER, quantity INTEGER, time_left INTEGER)`,
		`INSERT INTO snapshots VALUES (111, 0, 1000)`,
		`INSERT INTO listings VALUES (111, 1, 2589, 100, 1, 2)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok, err := s.LatestSnapshot(ctx, alliance); err != nil || ok {
		t.Errorf("legacy snapshot should be discarded, ok=%v err=%v", ok, err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'listings'`).Scan(&n)
	if n != 0 {
		t.Error("legacy listings table should be dropped")
	}
}
