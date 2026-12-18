package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/catalog"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
)

var (
	ctx      = context.Background()
	t0       = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	alliance = market.House{ID: 111, Faction: market.Alliance}
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSnapshotRoundTrip(t *testing.T) {
	s := openTemp(t)
	if _, ok, err := s.LatestSnapshot(ctx, alliance); err != nil || ok {
		t.Fatalf("expected no snapshot, got ok=%v err=%v", ok, err)
	}

	first := market.Snapshot{House: alliance, TakenAt: t0, Listings: []market.Listing{
		{AuctionID: 1, ItemID: 2589, UnitPrice: 100, Quantity: 5, TimeLeft: market.Long},
		{AuctionID: 2, ItemID: 2770, UnitPrice: 25, Quantity: 20, TimeLeft: market.VeryLong},
	}}
	if err := s.ReplaceSnapshot(ctx, first, nil); err != nil {
		t.Fatal(err)
	}
	second := market.Snapshot{House: alliance, TakenAt: t0.Add(time.Hour), Listings: []market.Listing{
		{AuctionID: 3, ItemID: 2589, UnitPrice: 90, Quantity: 1, TimeLeft: market.Short},
	}}
	obs := &sales.Observation{HouseID: 111, From: t0, To: second.TakenAt,
		Sales: []market.Sale{{HouseID: 111, ItemID: 2589, Units: 5, ObservedAt: second.TakenAt}}}
	if err := s.ReplaceSnapshot(ctx, second, obs); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.LatestSnapshot(ctx, alliance)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if !got.TakenAt.Equal(second.TakenAt) || len(got.Listings) != 1 || got.Listings[0] != second.Listings[0] {
		t.Errorf("got %+v", got)
	}

	observed, err := s.Observed(ctx, t0.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(observed) != 1 || observed[0].Duration != time.Hour || observed[0].House != alliance {
		t.Errorf("observed = %+v", observed)
	}
	// Clipped to the window.
	observed, _ = s.Observed(ctx, t0.Add(15*time.Minute))
	if len(observed) != 1 || observed[0].Duration != 45*time.Minute {
		t.Errorf("clipped observed = %+v", observed)
	}

	totals, err := s.SalesSince(ctx, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(totals) != 1 || totals[0].Units != 5 || totals[0].HouseID != 111 || totals[0].ItemID != 2589 {
		t.Errorf("totals = %+v", totals)
	}
}

func TestSalesSinceAndPrune(t *testing.T) {
	s := openTemp(t)
	for i, units := range []int{2, 3, 4} {
		at := t0.Add(time.Duration(i) * 24 * time.Hour)
		obs := &sales.Observation{HouseID: 111, From: at.Add(-time.Hour), To: at,
			Sales: []market.Sale{{HouseID: 111, ItemID: 1, Units: units, ObservedAt: at}}}
		if err := s.ReplaceSnapshot(ctx, market.Snapshot{House: alliance, TakenAt: at}, obs); err != nil {
			t.Fatal(err)
		}
	}
	totals, err := s.SalesSince(ctx, t0.Add(12*time.Hour))
	if err != nil || len(totals) != 1 || totals[0].Units != 7 {
		t.Fatalf("totals = %+v, err %v", totals, err)
	}
	if err := s.PruneHistory(ctx, t0.Add(36*time.Hour)); err != nil {
		t.Fatal(err)
	}
	totals, _ = s.SalesSince(ctx, t0.Add(-time.Hour))
	observed, _ := s.Observed(ctx, t0.Add(-time.Hour))
	if len(totals) != 1 || totals[0].Units != 4 || len(observed) != 1 || observed[0].Duration != time.Hour {
		t.Errorf("after prune: totals %+v, observed %+v", totals, observed)
	}
}

func TestItemCache(t *testing.T) {
	s := openTemp(t)
	entries := []catalog.Entry{
		{Item: market.Item{ID: 2589, Name: "Leinenstoff", VendorPrice: 13}, Found: true, CheckedAt: t0},
		{Item: market.Item{ID: 9999}, CheckedAt: t0},
	}
	if err := s.SaveItems(ctx, entries, "de_DE"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveItems(ctx, []catalog.Entry{{Item: market.Item{ID: 2589, Name: "Linen Cloth"}, Found: true, CheckedAt: t0}}, "en_US"); err != nil {
		t.Fatal(err)
	}

	got, err := s.Items(ctx, []int{2589, 9999, 1}, "de_DE")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[2589] != entries[0] || got[9999] != entries[1] {
		t.Errorf("got %+v", got)
	}

	// Updating overwrites.
	entries[1] = catalog.Entry{Item: market.Item{ID: 9999, Name: "Neu"}, Found: true, CheckedAt: t0.Add(time.Hour)}
	if err := s.SaveItems(ctx, entries[1:], "de_DE"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Items(ctx, []int{9999}, "de_DE")
	if got[9999] != entries[1] {
		t.Errorf("update failed: %+v", got[9999])
	}

	if got, err := s.Items(ctx, nil, "de_DE"); err != nil || len(got) != 0 {
		t.Errorf("empty lookup = %v, %v", got, err)
	}
}

func TestItemsChunksLargeLookups(t *testing.T) {
	s := openTemp(t)
	var entries []catalog.Entry
	var ids []int
	for id := 1; id <= 2500; id++ {
		entries = append(entries, catalog.Entry{Item: market.Item{ID: id, Name: "x"}, Found: true, CheckedAt: t0})
		ids = append(ids, id)
	}
	if err := s.SaveItems(ctx, entries, "de_DE"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Items(ctx, ids, "de_DE")
	if err != nil || len(got) != 2500 {
		t.Errorf("got %d items, err %v", len(got), err)
	}
}

func TestOpenInMemory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.ReplaceSnapshot(ctx, market.Snapshot{House: alliance, TakenAt: t0}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.LatestSnapshot(ctx, alliance); !ok {
		t.Error("in-memory database should keep data across calls")
	}
}
