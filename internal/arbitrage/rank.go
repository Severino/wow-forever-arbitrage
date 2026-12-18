package arbitrage

import (
	"fmt"
	"sort"
	"strings"
)

// SortKey selects how opportunities are ranked.
type SortKey string

// Available rankings.
const (
	ByDailyProfit SortKey = "daily"  // expected profit per day (default)
	ByTotalProfit SortKey = "total"  // profit if every profitable unit sells
	ByUnitProfit  SortKey = "margin" // profit per unit
	ByROI         SortKey = "roi"    // profit relative to buy price
)

// SortKeys lists the valid keys for help texts.
var SortKeys = []SortKey{ByDailyProfit, ByTotalProfit, ByUnitProfit, ByROI}

// ParseSortKey validates a user supplied sort key.
func ParseSortKey(s string) (SortKey, error) {
	key := SortKey(strings.ToLower(strings.TrimSpace(s)))
	for _, k := range SortKeys {
		if k == key {
			return k, nil
		}
	}
	return "", fmt.Errorf("unknown sort key %q (valid: %v)", s, SortKeys)
}

// Rank sorts opportunities in place, best first. Ties fall back to total
// profit and then item ID so the order is stable. With ByDailyProfit and no
// sales history yet, every daily profit is zero and the ranking falls back
// to total profit.
func Rank(ops []Opportunity, key SortKey) {
	primary := map[SortKey]func(o Opportunity) float64{
		ByDailyProfit: func(o Opportunity) float64 { return float64(o.DailyProfit) },
		ByTotalProfit: func(o Opportunity) float64 { return float64(o.TotalProfit) },
		ByUnitProfit:  func(o Opportunity) float64 { return float64(o.UnitProfit) },
		ByROI:         func(o Opportunity) float64 { return o.ROI() },
	}[key]
	if primary == nil {
		primary = func(o Opportunity) float64 { return float64(o.DailyProfit) }
	}
	sort.SliceStable(ops, func(i, j int) bool {
		a, b := ops[i], ops[j]
		if pa, pb := primary(a), primary(b); pa != pb {
			return pa > pb
		}
		if a.TotalProfit != b.TotalProfit {
			return a.TotalProfit > b.TotalProfit
		}
		return a.ItemID < b.ItemID
	})
}
