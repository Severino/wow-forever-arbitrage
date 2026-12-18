package arbitrage

import (
	"math"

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
	// Undercut is how far below the cheapest competing listing we sell.
	Undercut market.Money
	// MinProfit is the smallest profit per unit worth trading.
	MinProfit market.Money
	// DemandHorizonDays caps the units bought at what the sell house is
	// expected to absorb in this many days.
	DemandHorizonDays float64
	// CrossFaction enables Alliance <-> Horde routes.
	CrossFaction bool
}

// Opportunity is one profitable route for one item.
type Opportunity struct {
	ItemID int            `json:"item_id"`
	Buy    market.Faction `json:"buy_house"`
	Sell   market.Faction `json:"sell_house"`

	Units        int          `json:"units"`         // units worth buying
	AvgBuyPrice  market.Money `json:"avg_buy_price"` // average unit price paid
	MaxBuyPrice  market.Money `json:"max_buy_price"` // most expensive unit still worth buying
	SellPrice    market.Money `json:"sell_price"`    // listing price in the sell house
	CompetingLow market.Money `json:"competing_low"` // cheapest competing listing in the sell house
	UnitProfit   market.Money `json:"unit_profit"`   // average profit per unit after fees
	TotalProfit  market.Money `json:"total_profit"`  // profit if all Units sell
	DepositPer   market.Money `json:"deposit_per"`   // refundable deposit per unit, 0 if unknown
	SalesPerDay  float64      `json:"sales_per_day"` // estimated units sold per day in the sell house
	DemandKnown  bool         `json:"demand_known"`  // false while sales history is too short
	DailyProfit  market.Money `json:"daily_profit"`  // expected profit per day given demand
}

// ROI is the average profit per unit relative to its buy price.
func (o Opportunity) ROI() float64 {
	if o.AvgBuyPrice == 0 {
		return 0
	}
	return float64(o.UnitProfit) / float64(o.AvgBuyPrice)
}

// Finder evaluates every route for a set of items.
type Finder struct {
	settings Settings
}

// NewFinder creates a Finder.
func NewFinder(s Settings) *Finder {
	if s.DemandHorizonDays <= 0 {
		s.DemandHorizonDays = 1
	}
	return &Finder{settings: s}
}

// Find returns every profitable opportunity for the given items. items
// supplies vendor prices for deposits and may be missing entries.
func (f *Finder) Find(books *Books, itemIDs []int, demand Demand, items map[int]market.Item) []Opportunity {
	var result []Opportunity
	for _, id := range itemIDs {
		for _, buy := range market.Factions {
			for _, sell := range market.Factions {
				if !f.routeAllowed(buy, sell) {
					continue
				}
				if o, ok := f.evaluate(books, id, buy, sell, demand, items[id]); ok {
					result = append(result, o)
				}
			}
		}
	}
	return result
}

func (f *Finder) routeAllowed(buy, sell market.Faction) bool {
	if buy == sell {
		return false
	}
	return f.settings.CrossFaction || !IsCrossFaction(buy, sell)
}

func (f *Finder) evaluate(books *Books, itemID int, buy, sell market.Faction, demand Demand, item market.Item) (Opportunity, bool) {
	lowest, ok := books.Lowest(sell, itemID)
	if !ok {
		return Opportunity{}, false // nothing to price against
	}
	sellPrice := lowest - f.settings.Undercut
	if sellPrice <= 0 {
		return Opportunity{}, false
	}

	fees := f.settings.Fees
	net := fees.NetProceeds(sell, sellPrice)
	perDay, known := demand.PerDay(sell, itemID)
	maxUnits := math.MaxInt
	if known && perDay > 0 {
		maxUnits = int(math.Ceil(perDay * f.settings.DemandHorizonDays))
	}

	o := Opportunity{
		ItemID: itemID, Buy: buy, Sell: sell,
		SellPrice: sellPrice, CompetingLow: lowest,
		SalesPerDay: perDay, DemandKnown: known,
	}
	var spent market.Money
	for _, l := range books.Listings(buy, itemID) {
		profit := net - fees.AcquisitionCost(buy, sell, l.UnitPrice)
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
	o.DepositPer = fees.Deposit(sell, item.VendorPrice)
	if known {
		o.DailyProfit = o.UnitProfit.Mul(math.Min(float64(o.Units), perDay))
	}
	return o, true
}
