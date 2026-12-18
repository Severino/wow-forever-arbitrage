// Package app contains the use cases of the tool. They are independent of
// the user interface: the CLI calls them today, and an HTTP API for a web
// frontend can call the very same methods later.
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/catalog"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
)

// SnapshotSource downloads the current listings of an auction house.
type SnapshotSource interface {
	Snapshot(ctx context.Context, rulesetID int, house market.House) (market.Snapshot, error)
}

// SnapshotStore persists snapshots and inferred sales.
type SnapshotStore interface {
	LatestSnapshot(ctx context.Context, house market.House) (market.Snapshot, bool, error)
	ReplaceSnapshot(ctx context.Context, snap market.Snapshot, obs *sales.Observation) error
	PruneHistory(ctx context.Context, before time.Time) error
}

// ItemCatalog resolves item names and vendor prices.
type ItemCatalog interface {
	Refresh(ctx context.Context, ids []int) (catalog.RefreshResult, error)
	Lookup(ctx context.Context, ids []int) (map[int]market.Item, error)
}

// HouseReport describes what one collection did for one house.
type HouseReport struct {
	House     market.House
	TakenAt   time.Time
	Listings  int
	UnitsSold int
	Unchanged bool // the API had no newer data than the stored snapshot
	Gap       bool // too long since the previous snapshot to infer sales
	Err       error
}

// CollectReport summarises one collection run.
type CollectReport struct {
	Houses       []HouseReport
	ItemsFetched int
	ItemsPending int   // items still without a name, looked up in later runs
	ItemsErr     error // item lookups are best effort; only fatal errors fail a run
}

// IsFatal reports whether err must stop the program instead of being
// retried later. Errors opt in by implementing Fatal() bool; the Blizzard
// client does so for 429 Too Many Requests.
func IsFatal(err error) bool {
	var f interface{ Fatal() bool }
	return errors.As(err, &f) && f.Fatal()
}

// ItemSelector picks the items worth a name lookup from fresh snapshots.
type ItemSelector func(snapshots []market.Snapshot) []int

// Collector pulls every tracked house, infers sales and stores the result.
type Collector struct {
	source      SnapshotSource
	store       SnapshotStore
	catalog     ItemCatalog
	selectItems ItemSelector
	rulesetID   int
	houses      []market.House
	salesWindow time.Duration
}

// NewCollector creates a Collector. History older than salesWindow is
// pruned. Only the items chosen by selectItems get a name lookup.
func NewCollector(source SnapshotSource, store SnapshotStore, catalog ItemCatalog, selectItems ItemSelector, rulesetID int, houses []market.House, salesWindow time.Duration) *Collector {
	return &Collector{
		source: source, store: store, catalog: catalog, selectItems: selectItems,
		rulesetID: rulesetID, houses: houses, salesWindow: salesWindow,
	}
}

// Collect runs one collection. A failing house does not stop the others,
// except for fatal errors such as a rate limit: then the run stops at once
// and sends no further requests. The returned error joins all house errors
// and a fatal item lookup error.
func (c *Collector) Collect(ctx context.Context) (CollectReport, error) {
	var report CollectReport
	var errs []error
	var snapshots []market.Snapshot
	var newest time.Time

	for _, house := range c.houses {
		hr, snap := c.collectHouse(ctx, house)
		report.Houses = append(report.Houses, hr)
		if hr.Err != nil {
			if IsFatal(hr.Err) {
				return report, hr.Err
			}
			errs = append(errs, hr.Err)
			continue
		}
		snapshots = append(snapshots, snap)
		if snap.TakenAt.After(newest) {
			newest = snap.TakenAt
		}
	}

	if itemIDs := c.selectItems(snapshots); len(itemIDs) > 0 {
		res, err := c.catalog.Refresh(ctx, itemIDs)
		report.ItemsFetched, report.ItemsPending, report.ItemsErr = res.Fetched, res.Pending, err
		if IsFatal(err) {
			return report, err
		}
	}
	if !newest.IsZero() {
		if err := c.store.PruneHistory(ctx, newest.Add(-c.salesWindow)); err != nil {
			errs = append(errs, err)
		}
	}
	return report, errors.Join(errs...)
}

func (c *Collector) collectHouse(ctx context.Context, house market.House) (HouseReport, market.Snapshot) {
	hr := HouseReport{House: house}
	fail := func(step string, err error) (HouseReport, market.Snapshot) {
		hr.Err = fmt.Errorf("%s house %d: %s: %w", house.Faction, house.ID, step, err)
		return hr, market.Snapshot{}
	}

	snap, err := c.source.Snapshot(ctx, c.rulesetID, house)
	if err != nil {
		return fail("download", err)
	}
	hr.TakenAt, hr.Listings = snap.TakenAt, len(snap.Listings)

	prev, hasPrev, err := c.store.LatestSnapshot(ctx, house)
	if err != nil {
		return fail("load previous snapshot", err)
	}
	if hasPrev && !snap.TakenAt.After(prev.TakenAt) {
		hr.Unchanged = true
		return hr, snap
	}

	var obs *sales.Observation
	if hasPrev {
		if o, ok := sales.Detect(prev, snap); ok {
			obs = &o
			hr.UnitsSold = o.UnitsSold()
		} else {
			hr.Gap = true
		}
	}
	if err := c.store.ReplaceSnapshot(ctx, snap, obs); err != nil {
		return fail("store", err)
	}
	return hr, snap
}
