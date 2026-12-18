package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/catalog"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
	"github.com/Severino/wow-forever-arbitrage/internal/storage"
)

const (
	linen   = 2589
	copper  = 2770
	unnamed = 424242
)

var (
	ctx      = context.Background()
	t0       = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	alliance = market.House{ID: 111, Faction: market.Alliance}
	horde    = market.House{ID: 114, Faction: market.Horde}
	neutral  = market.House{ID: 117, Faction: market.Neutral}
	houses   = []market.House{alliance, horde, neutral}
)

// scriptedSource returns the snapshots it is given, per house.
type scriptedSource struct {
	snaps map[int]market.Snapshot
	fail  map[int]error
}

func (s *scriptedSource) Snapshot(_ context.Context, rulesetID int, h market.House) (market.Snapshot, error) {
	if err := s.fail[h.ID]; err != nil {
		return market.Snapshot{}, err
	}
	snap := s.snaps[h.ID]
	snap.House = h
	return snap, nil
}

// fakeCatalog knows a fixed set of names.
type fakeCatalog struct {
	names     map[int]string
	refreshed []int
	err       error
}

func (f *fakeCatalog) Refresh(_ context.Context, ids []int) (catalog.RefreshResult, error) {
	f.refreshed = append(f.refreshed, ids...)
	return catalog.RefreshResult{Fetched: len(ids)}, f.err
}

// allItems selects every listed item for a name lookup.
func allItems(snaps []market.Snapshot) []int {
	seen := map[int]bool{}
	var ids []int
	for _, s := range snaps {
		for _, id := range s.ItemIDs() {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// fatalError mimics a 429 from the API.
type fatalError struct{}

func (fatalError) Error() string { return "429 Too Many Requests" }
func (fatalError) Fatal() bool   { return true }

func (f *fakeCatalog) Lookup(_ context.Context, ids []int) (map[int]market.Item, error) {
	out := map[int]market.Item{}
	for _, id := range ids {
		if name, ok := f.names[id]; ok {
			out[id] = market.Item{ID: id, Name: name}
		}
	}
	return out, nil
}

func listing(auction int64, item int, price market.Money, qty int, tl market.TimeLeft) market.Listing {
	return market.Listing{AuctionID: auction, ItemID: item, UnitPrice: price, Quantity: qty, TimeLeft: tl}
}

func newStore(t *testing.T) *storage.Store {
	t.Helper()
	s, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var settings = arbitrage.Settings{
	Fees: arbitrage.FeeSchedule{Houses: map[market.Faction]arbitrage.HouseFees{
		market.Alliance: {Cut: 0.05}, market.Horde: {Cut: 0.05}, market.Neutral: {Cut: 0.15},
	}},
	Undercut: 1,
	Faction:  market.Alliance,
}

func TestCollectAndRank(t *testing.T) {
	store := newStore(t)
	catalog := &fakeCatalog{names: map[int]string{linen: "Leinenstoff", copper: "Kupfererz"}}
	source := &scriptedSource{snaps: map[int]market.Snapshot{
		alliance.ID: {TakenAt: t0, Listings: []market.Listing{
			listing(1, linen, 1000, 10, market.VeryLong),
			listing(2, linen, 1000, 10, market.VeryLong),
			listing(3, copper, 50, 10, market.VeryLong),
			listing(4, unnamed, 1000, 1, market.VeryLong),
		}},
		horde.ID: {TakenAt: t0, Listings: []market.Listing{
			listing(10, copper, 500, 5, market.VeryLong),
		}},
		neutral.ID: {TakenAt: t0, Listings: []market.Listing{
			listing(20, linen, 100, 20, market.VeryLong),
			listing(21, unnamed, 10, 1, market.VeryLong),
		}},
	}}
	collector := NewCollector(source, store, catalog, allItems, 2, houses, 72*time.Hour)

	report, err := collector.Collect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Houses) != 3 || report.Houses[0].Listings != 4 || report.ItemsFetched != 3 {
		t.Errorf("report = %+v", report)
	}

	// Same timestamp again: nothing changes.
	report, err = collector.Collect(ctx)
	if err != nil || !report.Houses[0].Unchanged {
		t.Fatalf("expected unchanged, got %+v, %v", report, err)
	}

	// Hourly snapshots without changes, then in the third hour the Alliance
	// linen auctions sold and copper sold out in the Horde house.
	advance := func(at time.Time) {
		for id, snap := range source.snaps {
			snap.TakenAt = at
			source.snaps[id] = snap
		}
	}
	for hour := 1; hour <= 2; hour++ {
		advance(t0.Add(time.Duration(hour) * time.Hour))
		if _, err := collector.Collect(ctx); err != nil {
			t.Fatal(err)
		}
	}
	advance(t0.Add(3 * time.Hour))
	a := source.snaps[alliance.ID]
	a.Listings = []market.Listing{
		listing(5, linen, 1000, 5, market.VeryLong),
		listing(3, copper, 50, 10, market.VeryLong),
		listing(4, unnamed, 1000, 1, market.VeryLong),
	}
	source.snaps[alliance.ID] = a
	h := source.snaps[horde.ID]
	h.Listings = []market.Listing{listing(11, copper, 600, 1, market.VeryLong)}
	source.snaps[horde.ID] = h

	report, err = collector.Collect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Houses[0].UnitsSold != 20 || report.Houses[1].UnitsSold != 5 {
		t.Errorf("units sold = %+v", report.Houses)
	}

	// After a long pause no sales are inferred and the gap is reported.
	advance(t0.Add(10 * time.Hour))
	report, err = collector.Collect(ctx)
	if err != nil || !report.Houses[0].Gap {
		t.Errorf("expected a gap, got %+v, %v", report.Houses[0], err)
	}

	service := NewOpportunityService(store, catalog, arbitrage.NewFinder(settings), houses, 72*time.Hour)
	result, err := service.Top(ctx, Query{SortBy: arbitrage.ByDailyProfit})
	if err != nil {
		t.Fatal(err)
	}
	if !result.HasDemandData || len(result.Houses) != 3 {
		t.Errorf("result meta = %+v", result)
	}
	if len(result.Rows) == 0 {
		t.Fatal("expected opportunities")
	}
	best := result.Rows[0]
	// Linen import: 20 units sold in 3 observed hours in Alliance = 160/day.
	// Buying 20 in Blackwater at 1s and selling at 9s 99c nets 8s 49c each.
	if best.ItemName != "Leinenstoff" || best.Kind != arbitrage.Import || best.Buy != market.Neutral || best.Sell != market.Alliance {
		t.Errorf("best = %+v", best)
	}
	if best.Units != 20 || best.UnitProfit != 849 || best.DailyProfit != 849*20 {
		t.Errorf("best numbers = units %d, unit %d, daily %d", best.Units, best.UnitProfit, best.DailyProfit)
	}
	if best.ROI != best.Opportunity.ROI() {
		t.Error("ROI should be copied into the row")
	}

	// The unnamed item gets a placeholder and can be filtered by it.
	result, err = service.Top(ctx, Query{NameFilter: regexp.MustCompile(`#424242`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 1 || result.Rows[0].ItemName != "Item #424242" {
		t.Errorf("placeholder filter = %+v", result.Rows)
	}

	// Copper is cheap in Alliance and expensive in Horde: an export listed in
	// Blackwater just below the Horde price, driven by Horde demand (40/day).
	result, err = service.Top(ctx, Query{NameFilter: regexp.MustCompile(`(?i)kupfer`)})
	if err != nil || len(result.Rows) != 1 {
		t.Fatalf("expected one copper export, got %+v, %v", result.Rows, err)
	}
	exp := result.Rows[0]
	if exp.Kind != arbitrage.Export || exp.Sell != market.Neutral || exp.Reference != market.Horde ||
		exp.SellPrice != 599 || exp.SalesPerDay != 40 || exp.UnitProfit != 459 {
		t.Errorf("copper export = %+v", exp)
	}

	// Type filter.
	result, err = service.Top(ctx, Query{Kind: arbitrage.Export})
	if err != nil || len(result.Rows) != 1 || result.Rows[0].ItemID != copper {
		t.Errorf("exports only = %+v, %v", result.Rows, err)
	}

	// Name filter and limit.
	result, err = service.Top(ctx, Query{NameFilter: regexp.MustCompile(`(?i)^leinen`), Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 1 || result.Rows[0].ItemID != linen || result.Matched != 1 {
		t.Errorf("filtered = %+v", result)
	}
}

func TestCollectContinuesAfterHouseFailure(t *testing.T) {
	store := newStore(t)
	catalog := &fakeCatalog{err: errors.New("item api down")}
	source := &scriptedSource{
		snaps: map[int]market.Snapshot{alliance.ID: {TakenAt: t0, Listings: []market.Listing{listing(1, linen, 1, 1, market.Long)}}},
		fail:  map[int]error{horde.ID: errors.New("boom")},
	}
	report, err := NewCollector(source, store, catalog, allItems, 2, []market.House{alliance, horde}, time.Hour).Collect(ctx)
	if err == nil {
		t.Fatal("expected the horde error")
	}
	if report.Houses[0].Err != nil || report.Houses[1].Err == nil {
		t.Errorf("house errors = %+v", report.Houses)
	}
	if report.ItemsErr == nil || len(catalog.refreshed) != 1 {
		t.Errorf("item refresh should still run for alliance: %+v", report)
	}
	if _, ok, _ := store.LatestSnapshot(ctx, alliance); !ok {
		t.Error("alliance snapshot should be stored")
	}
}

func TestTopWithoutData(t *testing.T) {
	service := NewOpportunityService(newStore(t), &fakeCatalog{}, arbitrage.NewFinder(settings), houses, time.Hour)
	if _, err := service.Top(ctx, Query{}); !errors.Is(err, ErrNoData) {
		t.Errorf("expected ErrNoData, got %v", err)
	}
}

func TestTopIgnoresUntrackedHouses(t *testing.T) {
	store := newStore(t)
	// An old house from a previous ruleset with lots of history.
	old := market.House{ID: 999, Faction: market.Neutral}
	obs := &sales.Observation{HouseID: old.ID, From: t0.Add(-48 * time.Hour), To: t0}
	if err := store.ReplaceSnapshot(ctx, market.Snapshot{House: old, TakenAt: t0}, obs); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceSnapshot(ctx, market.Snapshot{House: alliance, TakenAt: t0}, nil); err != nil {
		t.Fatal(err)
	}
	service := NewOpportunityService(store, &fakeCatalog{}, arbitrage.NewFinder(settings), houses, 72*time.Hour)
	result, err := service.Top(ctx, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if result.HasDemandData {
		t.Error("demand of an untracked house must not count")
	}
}

func TestCollectStopsAtOnceOnFatalHouseError(t *testing.T) {
	store := newStore(t)
	cat := &fakeCatalog{}
	source := &scriptedSource{
		snaps: map[int]market.Snapshot{neutral.ID: {TakenAt: t0}},
		fail:  map[int]error{alliance.ID: fmt.Errorf("download: %w", fatalError{})},
	}
	report, err := NewCollector(source, store, cat, allItems, 2, houses, time.Hour).Collect(ctx)
	if !IsFatal(err) {
		t.Fatalf("expected a fatal error, got %v", err)
	}
	if len(report.Houses) != 1 || len(cat.refreshed) != 0 {
		t.Errorf("no further houses or lookups after a fatal error: %+v, refreshed %v", report.Houses, cat.refreshed)
	}
}

func TestCollectReturnsFatalItemError(t *testing.T) {
	store := newStore(t)
	cat := &fakeCatalog{err: fmt.Errorf("look up item 1: %w", fatalError{})}
	source := &scriptedSource{snaps: map[int]market.Snapshot{
		alliance.ID: {TakenAt: t0, Listings: []market.Listing{listing(1, linen, 1, 1, market.Long)}},
	}}
	report, err := NewCollector(source, store, cat, allItems, 2, []market.House{alliance}, time.Hour).Collect(ctx)
	if !IsFatal(err) || report.ItemsErr == nil {
		t.Errorf("expected the fatal item error to fail the run: %v", err)
	}
	if IsFatal(errors.New("plain")) || IsFatal(nil) {
		t.Error("ordinary errors are not fatal")
	}
}
