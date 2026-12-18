package arbitrage

import (
	"testing"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

const (
	linen  = 2589
	copper = 2770
)

var fees = FeeSchedule{
	Houses: map[market.Faction]HouseFees{
		market.Alliance: {Cut: 0.05, DepositRate: 0.60},
		market.Horde:    {Cut: 0.05, DepositRate: 0.60},
		market.Neutral:  {Cut: 0.15, DepositRate: 3.00},
	},
}

// demandMap is a test double for Demand.
type demandMap map[market.Faction]map[int]float64

func (d demandMap) PerDay(f market.Faction, itemID int) (float64, bool) {
	v, ok := d[f][itemID]
	return v, ok
}

func house(f market.Faction, listings ...market.Listing) market.Snapshot {
	return market.Snapshot{House: market.House{ID: int(f), Faction: f}, Listings: listings}
}

func listing(item int, price market.Money, qty int) market.Listing {
	return market.Listing{ItemID: item, UnitPrice: price, Quantity: qty}
}

func TestFeeSchedule(t *testing.T) {
	if got := fees.NetProceeds(market.Neutral, 1000); got != 850 {
		t.Errorf("neutral net = %d", got)
	}
	if got := fees.NetProceeds(market.Horde, 1000); got != 950 {
		t.Errorf("horde net = %d", got)
	}
	if got := fees.Deposit(market.Neutral, 20); got != 60 {
		t.Errorf("deposit = %d", got)
	}
}

func TestBooks(t *testing.T) {
	b := NewBooks([]market.Snapshot{
		house(market.Alliance, listing(linen, 30, 1), listing(linen, 10, 1), listing(copper, 5, 1)),
		house(market.Horde, listing(linen, 20, 1)),
	})
	if low, ok := b.Lowest(market.Alliance, linen); !ok || low != 10 {
		t.Errorf("lowest = %d, %v", low, ok)
	}
	if _, ok := b.Lowest(market.Neutral, linen); ok {
		t.Error("expected no neutral listing")
	}
	if ids := b.ItemIDs(); len(ids) != 2 || ids[0] != linen || ids[1] != copper {
		t.Errorf("ItemIDs = %v", ids)
	}
	if l := b.Listings(market.Alliance, linen); l[0].UnitPrice != 10 || l[1].UnitPrice != 30 {
		t.Errorf("listings not sorted: %+v", l)
	}
}

func TestFindWalksTheBookUntilUnprofitable(t *testing.T) {
	books := NewBooks([]market.Snapshot{
		house(market.Alliance, listing(linen, 100, 5), listing(linen, 200, 5), listing(linen, 900, 5)),
		house(market.Neutral, listing(linen, 1001, 1)),
	})
	f := NewFinder(Settings{Fees: fees, Undercut: 1, Faction: market.Alliance})
	items := map[int]market.Item{linen: {ID: linen, VendorPrice: 10}}

	ops := f.Find(books, []int{linen}, demandMap{}, items)
	if len(ops) != 1 {
		t.Fatalf("got %d opportunities: %+v", len(ops), ops)
	}
	o := ops[0]
	// Sell at 1000, net 850. Units at 100 and 200 qualify, 900 does not.
	if o.Buy != market.Alliance || o.Sell != market.Neutral {
		t.Errorf("route = %v -> %v", o.Buy, o.Sell)
	}
	if o.SellPrice != 1000 || o.CompetingLow != 1001 {
		t.Errorf("sell price = %d, competing = %d", o.SellPrice, o.CompetingLow)
	}
	if o.Units != 10 || o.AvgBuyPrice != 150 || o.MaxBuyPrice != 200 {
		t.Errorf("units=%d avg=%d max=%d", o.Units, o.AvgBuyPrice, o.MaxBuyPrice)
	}
	if o.TotalProfit != 5*750+5*650 || o.UnitProfit != 700 {
		t.Errorf("total=%d unit=%d", o.TotalProfit, o.UnitProfit)
	}
	if o.DepositPer != 30 {
		t.Errorf("deposit = %d", o.DepositPer)
	}
	if o.DemandKnown || o.DailyProfit != 0 {
		t.Errorf("no demand data expected, got %+v", o)
	}
	if roi := o.ROI(); roi < 4.66 || roi > 4.67 {
		t.Errorf("ROI = %f", roi)
	}
}

func TestFindCapsUnitsByDemand(t *testing.T) {
	books := NewBooks([]market.Snapshot{
		house(market.Horde, listing(copper, 10, 100)),
		house(market.Neutral, listing(copper, 100, 1)),
	})
	f := NewFinder(Settings{Fees: fees, DemandHorizonDays: 2, Faction: market.Horde})
	demand := demandMap{market.Neutral: {copper: 7.5}}

	ops := f.Find(books, []int{copper}, demand, nil)
	if len(ops) != 1 {
		t.Fatalf("got %+v", ops)
	}
	o := ops[0]
	if o.Units != 15 {
		t.Errorf("units = %d, want 15 (7.5/day for 2 days)", o.Units)
	}
	if !o.DemandKnown || o.DailyProfit != o.UnitProfit.Mul(7.5) {
		t.Errorf("daily profit = %d, unit profit %d", o.DailyProfit, o.UnitProfit)
	}
}

func TestFindOnlyTradesBetweenHomeFactionAndNeutral(t *testing.T) {
	books := NewBooks([]market.Snapshot{
		house(market.Alliance, listing(linen, 100, 1)),
		house(market.Horde, listing(linen, 290, 1), listing(copper, 1000, 1)),
		house(market.Neutral, listing(linen, 300, 1), listing(copper, 100, 1)),
	})
	ops := NewFinder(Settings{Fees: fees, Faction: market.Alliance}).Find(books, []int{linen, copper}, demandMap{}, nil)
	if len(ops) != 1 || ops[0].Buy != market.Alliance || ops[0].Sell != market.Neutral || ops[0].ItemID != linen {
		t.Fatalf("alliance player: got %+v", ops)
	}

	ops = NewFinder(Settings{Fees: fees, Faction: market.Horde}).Find(books, []int{linen, copper}, demandMap{}, nil)
	if len(ops) != 1 || ops[0].Buy != market.Neutral || ops[0].Sell != market.Horde || ops[0].ItemID != copper {
		t.Fatalf("horde player: got %+v", ops)
	}
	// 1000 * 0.95 = 950 net, bought for 100.
	if ops[0].UnitProfit != 850 {
		t.Errorf("unit profit = %d", ops[0].UnitProfit)
	}

	strict := NewFinder(Settings{Fees: fees, Faction: market.Horde, MinProfit: 851})
	if ops := strict.Find(books, []int{copper}, demandMap{}, nil); len(ops) != 0 {
		t.Errorf("min profit should filter, got %+v", ops)
	}
}

func TestFindSkipsItemsWithoutReferencePrice(t *testing.T) {
	books := NewBooks([]market.Snapshot{house(market.Alliance, listing(linen, 1, 1))})
	if ops := NewFinder(Settings{Fees: fees, Faction: market.Alliance}).Find(books, []int{linen}, demandMap{}, nil); len(ops) != 0 {
		t.Errorf("got %+v", ops)
	}
	books = NewBooks([]market.Snapshot{
		house(market.Alliance, listing(linen, 1, 1)),
		house(market.Neutral, listing(linen, 1, 1)),
	})
	if ops := NewFinder(Settings{Fees: fees, Undercut: 1, Faction: market.Alliance}).Find(books, []int{linen}, demandMap{}, nil); len(ops) != 0 {
		t.Errorf("undercut to zero must be skipped, got %+v", ops)
	}
}

func TestRank(t *testing.T) {
	ops := []Opportunity{
		{ItemID: 1, DailyProfit: 10, TotalProfit: 100, UnitProfit: 50, AvgBuyPrice: 100},
		{ItemID: 2, DailyProfit: 30, TotalProfit: 50, UnitProfit: 10, AvgBuyPrice: 5},
		{ItemID: 3, DailyProfit: 10, TotalProfit: 200, UnitProfit: 20, AvgBuyPrice: 100},
	}
	order := func() []int {
		ids := make([]int, len(ops))
		for i, o := range ops {
			ids[i] = o.ItemID
		}
		return ids
	}
	cases := map[SortKey][]int{
		ByDailyProfit: {2, 3, 1},
		ByTotalProfit: {3, 1, 2},
		ByUnitProfit:  {1, 3, 2},
		ByROI:         {2, 1, 3},
	}
	for key, want := range cases {
		Rank(ops, key)
		got := order()
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: got %v, want %v", key, got, want)
				break
			}
		}
	}
}

func TestParseSortKey(t *testing.T) {
	if k, err := ParseSortKey(" ROI "); err != nil || k != ByROI {
		t.Errorf("got %q, %v", k, err)
	}
	if _, err := ParseSortKey("random"); err == nil {
		t.Error("expected error")
	}
}

func TestROIZeroPrice(t *testing.T) {
	if (Opportunity{}).ROI() != 0 {
		t.Error("ROI of zero price should be 0")
	}
}
