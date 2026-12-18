// Package arbitrage turns auction house snapshots into ranked trade
// opportunities: buy cheaply in one house, resell in another.
package arbitrage

import "github.com/Severino/wow-forever-arbitrage/internal/market"

// HouseFees are the costs of selling in one auction house.
type HouseFees struct {
	// Cut is the share of the sale price the house keeps (0.05 = 5%).
	Cut float64
	// DepositRate is the deposit as a share of the vendor price for the
	// posting duration you use. It is refunded when the item sells, so it is
	// capital at risk rather than a cost.
	DepositRate float64
}

// FeeSchedule holds the fees of all houses.
type FeeSchedule struct {
	Houses map[market.Faction]HouseFees
}

// NetProceeds is what the seller receives after the house's cut.
func (f FeeSchedule) NetProceeds(sell market.Faction, price market.Money) market.Money {
	return price - price.Mul(f.Houses[sell].Cut)
}

// Deposit is the refundable deposit for posting one unit in the sell house.
func (f FeeSchedule) Deposit(sell market.Faction, vendorPrice market.Money) market.Money {
	return vendorPrice.Mul(f.Houses[sell].DepositRate)
}
