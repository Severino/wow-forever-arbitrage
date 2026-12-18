// Package app contains the use cases of the tool. They are independent of
// the user interface: the CLI calls them today, and an HTTP API for a web
// frontend can call the very same methods later.
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	Refresh(ctx context.Context, ids []int) (int, error)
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
	ItemsErr     error // item lookups are best effort and never fail a run
}

// Collector pulls every tracked house, infers sales and stores the result.
type Collector struct {
	source      SnapshotSource
	store       SnapshotStore
	catalog     ItemCatalog
	rulesetID   int
	houses      []market.House
	salesWindow time.Duration
}

// NewCollector creates a Collector. History older than salesWindow is pruned.
func NewCollector(source SnapshotSource, store SnapshotStore, catalog ItemCatalog, rulesetID int, houses []market.House, salesWindow time.Duration) *Collector {
	return &Collector{
		source: source, store: store, catalog: catalog,
		rulesetID: rulesetID, houses: houses, salesWindow: salesWindow,
	}
}

// Collect runs one collection. A failing house does not stop the others;
// the returned error joins all house errors.
func (c *Collector) Collect(ctx context.Context) (CollectReport, error) {
	var report CollectReport
	var errs []error
	var itemIDs []int
	var newest time.Time

	for _, house := range c.houses {
		hr, snap := c.collectHouse(ctx, house)
		report.Houses = append(report.Houses, hr)
		if hr.Err != nil {
			errs = append(errs, hr.Err)
			continue
		}
		itemIDs = append(itemIDs, snap.ItemIDs()...)
		if snap.TakenAt.After(newest) {
			newest = snap.TakenAt
		}
	}

	if len(itemIDs) > 0 {
		report.ItemsFetched, report.ItemsErr = c.catalog.Refresh(ctx, unique(itemIDs))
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

func unique(ids []int) []int {
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}
