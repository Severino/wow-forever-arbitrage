// Package sales infers purchases by comparing consecutive snapshots of the
// same auction house. The API exposes no sales history, so this is an
// estimate: cancelled auctions look like sales, and auctions listed and
// bought between two snapshots are never seen.
package sales

import (
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// MaxGap is the longest time between two snapshots that still yields a
// usable observation. Over longer gaps most vanished auctions could simply
// have expired, so the interval is neither counted as observed nor mined
// for sales. This keeps downtime (a sleeping laptop, a stopped collector)
// from looking like a period without sales.
const MaxGap = 3 * time.Hour

// Observation is the interval between two snapshots of one house together
// with the sales detected in it.
type Observation struct {
	HouseID int
	From    time.Time
	To      time.Time
	Sales   []market.Sale
}

// Detect compares two snapshots of the same house. ok is false when they
// cannot be compared: different houses, not chronological, or too far apart.
//
// An auction counts as sold when it disappears although it could not have
// expired in the time between the snapshots (its time-left bucket
// guarantees more remaining time than the gap). A listing whose quantity
// shrank counts the difference as sold, which covers partial commodity
// purchases. Sales are aggregated per item.
func Detect(prev, curr market.Snapshot) (obs Observation, ok bool) {
	gap := curr.TakenAt.Sub(prev.TakenAt)
	if prev.House.ID != curr.House.ID || gap <= 0 || gap > MaxGap {
		return Observation{}, false
	}

	current := make(map[int64]market.Listing, len(curr.Listings))
	for _, l := range curr.Listings {
		current[l.AuctionID] = l
	}

	unitsByItem := map[int]int{}
	var order []int
	for _, old := range prev.Listings {
		sold := soldUnits(old, current, gap)
		if sold == 0 {
			continue
		}
		if _, seen := unitsByItem[old.ItemID]; !seen {
			order = append(order, old.ItemID)
		}
		unitsByItem[old.ItemID] += sold
	}

	obs = Observation{HouseID: curr.House.ID, From: prev.TakenAt, To: curr.TakenAt}
	for _, itemID := range order {
		obs.Sales = append(obs.Sales, market.Sale{
			HouseID:    curr.House.ID,
			ItemID:     itemID,
			Units:      unitsByItem[itemID],
			ObservedAt: curr.TakenAt,
		})
	}
	return obs, true
}

// UnitsSold sums the units of all sales in the observation.
func (o Observation) UnitsSold() int {
	total := 0
	for _, s := range o.Sales {
		total += s.Units
	}
	return total
}

func soldUnits(old market.Listing, current map[int64]market.Listing, gap time.Duration) int {
	now, stillListed := current[old.AuctionID]
	if stillListed {
		if now.Quantity < old.Quantity {
			return old.Quantity - now.Quantity
		}
		return 0
	}
	if gap < old.TimeLeft.MinRemaining() {
		return old.Quantity
	}
	return 0 // may simply have expired
}
