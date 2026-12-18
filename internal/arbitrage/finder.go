package arbitrage

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// Demand reports how many units of an item sell per day in a house.
// known is false while there is not enough history to tell.
type Demand interface {
	PerDay(f market.Faction, itemID int) (units float64, known bool)
}

// Settings tune how opportunities are found.
type Settings struct {
	Fees FeeSchedule
	// Undercut is how far below the reference price we list.
	Undercut market.Money
	// MinProfit is the smallest profit per unit worth trading.
	MinProfit market.Money
	// DemandHorizonDays caps the units bought at what the market is
	// expected to absorb in this many days.
	DemandHorizonDays float64
	// Faction is the player's own faction. A character can only use its own
	// faction's house and Blackwater.
	Faction market.Faction
}

// Kind tells the two trade patterns apart.
type Kind string

const (
	// Export buys in your faction's house and lists in Blackwater, priced
	// just below the other faction's house. It relies on players of the
	// other faction finding the cheaper offer in Blackwater.
	Export Kind = "export"
	// Import buys in Blackwater and resells in your faction's house. You
	// complete both legs yourself, independent of the other faction.
	Import Kind = "import"
)

// ParseKind validates a user supplied kind. An empty string means both.
func ParseKind(s string) (Kind, error) {
	switch k := Kind(strings.ToLower(strings.TrimSpace(s))); k {
	case "", Export, Import:
		return k, nil
	}
	return "", fmt.Errorf("unknown type %q (valid: export, import)", s)
}

// route describes where an opportunity buys, where it lists and which
// house sets the target price and the demand.
type route struct {
	kind      Kind
	buy       market.Faction
	sell      market.Faction // the house you list in
	reference market.Faction // the house whose price and buyers you target
}

// Opportunity is one profitable trade for one item.
type Opportunity struct {
	ItemID    int            `json:"item_id"`
	Kind      Kind           `json:"kind"`
	Buy       market.Faction `json:"buy_house"`
	Sell      market.Faction `json:"sell_house"`
	Reference market.Faction `json:"reference_house"`

	Units        int          `json:"units"`          // units worth buying
	AvgBuyPrice  market.Money `json:"avg_buy_price"`  // average unit price paid
	MaxBuyPrice  market.Money `json:"max_buy_price"`  // most expensive unit still worth buying
	ReferenceLow market.Money `json:"reference_low"`  // cheapest listing in the reference house
	SellPrice    market.Money `json:"sell_price"`     // your listing price: ReferenceLow minus undercut
	SellHouseLow market.Money `json:"sell_house_low"` // cheapest listing in the house you list in, 0 if none
	UndercutRisk bool         `json:"undercut_risk"`  // the sell house already lists below SellPrice
	UnitProfit   market.Money `json:"unit_profit"`    // average profit per unit after fees
	TotalProfit  market.Money `json:"total_profit"`   // profit if all Units sell
	DepositPer   market.Money `json:"deposit_per"`    // refundable deposit per unit, 0 if unknown
	SalesPerDay  float64      `json:"sales_per_day"`  // estimated units sold per day in the reference house
	DemandKnown  bool         `json:"demand_known"`   // false while sales history is too short
	DailyProfit  market.Money `json:"daily_profit"`   // expected profit per day given demand
}

// ROI is the average profit per unit relative to its buy price.
func (o Opportunity) ROI() float64 {
	if o.AvgBuyPrice == 0 {
		return 0
	}
	return float64(o.UnitProfit) / float64(o.AvgBuyPrice)
}

// Finder evaluates both trade patterns for a set of items.
type Finder struct {
	settings Settings
	routes   []route
}

// NewFinder creates a Finder for the configured faction.
func NewFinder(s Settings) *Finder {
	if s.DemandHorizonDays <= 0 {
		s.DemandHorizonDays = 1
	}
	home := s.Faction
	return &Finder{
		settings: s,
		routes: []route{
			{kind: Export, buy: home, sell: market.Neutral, reference: home.Opponent()},
			{kind: Import, buy: market.Neutral, sell: home, reference: home},
		},
	}
}

// Find returns every profitable opportunity for the given items. items
// supplies vendor prices for deposits and may be missing entries.
func (f *Finder) Find(books *Books, itemIDs []int, demand Demand, items map[int]market.Item) []Opportunity {
	var result []Opportunity
	for _, id := range itemIDs {
		for _, r := range f.routes {
			if o, ok := f.evaluate(books, id, r, demand, items[id]); ok {
				result = append(result, o)
			}
		}
	}
	return result
}

func (f *Finder) evaluate(books *Books, itemID int, r route, demand Demand, item market.Item) (Opportunity, bool) {
	refLow, ok := books.Lowest(r.reference, itemID)
	if !ok {
		return Opportunity{}, false // nothing to price against
	}
	sellPrice := refLow - f.settings.Undercut
	if sellPrice <= 0 {
		return Opportunity{}, false
	}

	fees := f.settings.Fees
	net := fees.NetProceeds(r.sell, sellPrice)
	perDay, known := demand.PerDay(r.reference, itemID)
	maxUnits := math.MaxInt
	if known && perDay > 0 {
		maxUnits = int(math.Ceil(perDay * f.settings.DemandHorizonDays))
	}

	o := Opportunity{
		ItemID: itemID, Kind: r.kind, Buy: r.buy, Sell: r.sell, Reference: r.reference,
		ReferenceLow: refLow, SellPrice: sellPrice,
		SalesPerDay: perDay, DemandKnown: known,
	}
	if low, ok := books.Lowest(r.sell, itemID); ok {
		o.SellHouseLow = low
		o.UndercutRisk = low < sellPrice
	}

	var spent market.Money
	for _, l := range books.Listings(r.buy, itemID) {
		profit := net - l.UnitPrice
		if profit < f.settings.MinProfit || profit <= 0 || o.Units >= maxUnits {
			break // books are sorted, later listings are no better
		}
		units := min(l.Quantity, maxUnits-o.Units)
		o.Units += units
		spent += l.UnitPrice * market.Money(units)
		o.TotalProfit += profit * market.Money(units)
		o.MaxBuyPrice = l.UnitPrice
	}
	if o.Units == 0 {
		return Opportunity{}, false
	}

	o.AvgBuyPrice = spent / market.Money(o.Units)
	o.UnitProfit = o.TotalProfit / market.Money(o.Units)
	o.DepositPer = fees.Deposit(r.sell, item.VendorPrice)
	if known {
		o.DailyProfit = o.UnitProfit.Mul(math.Min(float64(o.Units), perDay))
	}
	return o, true
}

// noDemand is a Demand without any history.
type noDemand struct{}

func (noDemand) PerDay(market.Faction, int) (float64, bool) { return 0, false }

// CandidateItems returns the items that offer a profitable trade to an
// Alliance or a Horde player right now, ignoring demand, best first. Only
// these items ever appear in a result, so only they need a name lookup.
// The Faction in s is ignored.
func CandidateItems(snapshots []market.Snapshot, s Settings) []int {
	books := NewBooks(snapshots)
	ids := books.ItemIDs()
	best := map[int]market.Money{}
	for _, f := range []market.Faction{market.Alliance, market.Horde} {
		s.Faction = f
		for _, o := range NewFinder(s).Find(books, ids, noDemand{}, nil) {
			best[o.ItemID] = max(best[o.ItemID], o.TotalProfit)
		}
	}
	out := make([]int, 0, len(best))
	for id := range best {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		if best[out[i]] != best[out[j]] {
			return best[out[i]] > best[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}
