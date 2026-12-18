package sales

import (
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// Total is the number of units of an item sold in a house within a window.
type Total struct {
	HouseID int
	ItemID  int
	Units   int
}

// Observed is how long a house was actually watched within a window.
type Observed struct {
	House    market.House
	Duration time.Duration
}

// MinObserved is how long a house must have been watched before its sales
// rates are trusted. Below this, demand is reported as unknown.
const MinObserved = 3 * time.Hour

// DemandModel estimates units sold per day per house and item. It
// implements arbitrage.Demand.
type DemandModel struct {
	perDay map[market.Faction]map[int]float64
}

// NewDemandModel turns sales totals into daily rates, dividing by the time
// each house was observed.
func NewDemandModel(totals []Total, observed []Observed) *DemandModel {
	m := &DemandModel{perDay: map[market.Faction]map[int]float64{}}
	days := map[int]float64{}
	faction := map[int]market.Faction{}
	for _, o := range observed {
		if o.Duration < MinObserved {
			continue
		}
		days[o.House.ID] = o.Duration.Hours() / 24
		faction[o.House.ID] = o.House.Faction
		if m.perDay[o.House.Faction] == nil {
			m.perDay[o.House.Faction] = map[int]float64{}
		}
	}
	for _, t := range totals {
		if d, ok := days[t.HouseID]; ok {
			m.perDay[faction[t.HouseID]][t.ItemID] += float64(t.Units) / d
		}
	}
	return m
}

// PerDay returns the estimated units sold per day. Items never seen sold in
// a sufficiently observed house report 0 with known set to true.
func (m *DemandModel) PerDay(f market.Faction, itemID int) (float64, bool) {
	items, known := m.perDay[f]
	return items[itemID], known
}

// HasData reports whether at least one house has enough history.
func (m *DemandModel) HasData() bool {
	return len(m.perDay) > 0
}
