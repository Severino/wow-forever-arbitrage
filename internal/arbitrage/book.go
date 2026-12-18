package arbitrage

import (
	"sort"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// Books indexes the listings of all houses by faction and item, each list
// sorted from cheapest to most expensive.
type Books struct {
	byFaction map[market.Faction]map[int][]market.Listing
}

// NewBooks builds order books from the latest snapshot of each house.
func NewBooks(snapshots []market.Snapshot) *Books {
	b := &Books{byFaction: map[market.Faction]map[int][]market.Listing{}}
	for _, s := range snapshots {
		items := b.byFaction[s.House.Faction]
		if items == nil {
			items = map[int][]market.Listing{}
			b.byFaction[s.House.Faction] = items
		}
		for _, l := range s.Listings {
			items[l.ItemID] = append(items[l.ItemID], l)
		}
	}
	for _, items := range b.byFaction {
		for _, listings := range items {
			sort.SliceStable(listings, func(i, j int) bool {
				return listings[i].UnitPrice < listings[j].UnitPrice
			})
		}
	}
	return b
}

// Listings returns the item's listings in one house, cheapest first.
func (b *Books) Listings(f market.Faction, itemID int) []market.Listing {
	return b.byFaction[f][itemID]
}

// Lowest returns the cheapest unit price of the item in one house.
func (b *Books) Lowest(f market.Faction, itemID int) (market.Money, bool) {
	listings := b.Listings(f, itemID)
	if len(listings) == 0 {
		return 0, false
	}
	return listings[0].UnitPrice, true
}

// ItemIDs returns every item listed in at least one house, ascending.
func (b *Books) ItemIDs() []int {
	seen := map[int]struct{}{}
	for _, items := range b.byFaction {
		for id := range items {
			seen[id] = struct{}{}
		}
	}
	ids := make([]int, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}
