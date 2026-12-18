package sales

import (
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

var t0 = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func snap(at time.Time, listings ...market.Listing) market.Snapshot {
	return market.Snapshot{House: market.House{ID: 111}, TakenAt: at, Listings: listings}
}

func TestDetect(t *testing.T) {
	prev := snap(t0,
		market.Listing{AuctionID: 1, ItemID: 100, Quantity: 5, TimeLeft: market.VeryLong}, // vanished: sold
		market.Listing{AuctionID: 2, ItemID: 100, Quantity: 3, TimeLeft: market.Long},     // vanished: sold
		market.Listing{AuctionID: 3, ItemID: 200, Quantity: 1, TimeLeft: market.Short},    // vanished: expired
		market.Listing{AuctionID: 4, ItemID: 200, Quantity: 1, TimeLeft: market.Medium},   // vanished: could have expired in 1h
		market.Listing{AuctionID: 5, ItemID: 300, Quantity: 200, TimeLeft: market.Long},   // partially bought
		market.Listing{AuctionID: 6, ItemID: 400, Quantity: 2, TimeLeft: market.Long},     // untouched
	)
	curr := snap(t0.Add(time.Hour),
		market.Listing{AuctionID: 5, ItemID: 300, Quantity: 150, TimeLeft: market.Long},
		market.Listing{AuctionID: 6, ItemID: 400, Quantity: 2, TimeLeft: market.Long},
		market.Listing{AuctionID: 7, ItemID: 100, Quantity: 9, TimeLeft: market.VeryLong}, // new
	)

	obs, ok := Detect(prev, curr)
	if !ok {
		t.Fatal("expected a valid observation")
	}
	if obs.HouseID != 111 || !obs.From.Equal(t0) || !obs.To.Equal(curr.TakenAt) || obs.UnitsSold() != 58 {
		t.Errorf("observation = %+v", obs)
	}
	got := obs.Sales
	want := []market.Sale{
		{HouseID: 111, ItemID: 100, Units: 8, ObservedAt: curr.TakenAt},
		{HouseID: 111, ItemID: 300, Units: 50, ObservedAt: curr.TakenAt},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sale %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestDetectGapIgnoresPossibleExpiry(t *testing.T) {
	prev := snap(t0, market.Listing{AuctionID: 1, ItemID: 100, Quantity: 1, TimeLeft: market.Long})
	obs, ok := Detect(prev, snap(t0.Add(150*time.Minute)))
	if !ok || len(obs.Sales) != 0 {
		t.Errorf("a LONG auction may expire within 2.5h, got %+v, %v", obs, ok)
	}
}

func TestDetectRejectsLongGaps(t *testing.T) {
	prev := snap(t0, market.Listing{AuctionID: 1, ItemID: 100, Quantity: 1, TimeLeft: market.VeryLong})
	if _, ok := Detect(prev, snap(t0.Add(MaxGap+time.Minute))); ok {
		t.Error("downtime longer than MaxGap must not count as an observation")
	}
}

func TestDetectRejectsMismatchedSnapshots(t *testing.T) {
	prev := snap(t0, market.Listing{AuctionID: 1, ItemID: 100, Quantity: 1, TimeLeft: market.VeryLong})
	if _, ok := Detect(prev, snap(t0)); ok {
		t.Error("same timestamp should not be comparable")
	}
	other := snap(t0.Add(time.Hour))
	other.House.ID = 114
	if _, ok := Detect(prev, other); ok {
		t.Error("different houses should not be comparable")
	}
}
