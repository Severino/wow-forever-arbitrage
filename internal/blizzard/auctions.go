package blizzard

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

type auctionItem struct {
	ID int `json:"id"`
}

type auctionDTO struct {
	ID        int64       `json:"id"`
	Item      auctionItem `json:"item"`
	Buyout    int64       `json:"buyout"`
	UnitPrice int64       `json:"unit_price"`
	Quantity  int         `json:"quantity"`
	TimeLeft  string      `json:"time_left"`
}

type auctionsResponse struct {
	Auctions []auctionDTO `json:"auctions"`
}

// toListing converts an API auction. Auctions without a buyout (bid only)
// cannot be bought instantly and are dropped.
func (a auctionDTO) toListing() (market.Listing, bool) {
	if a.Quantity <= 0 {
		return market.Listing{}, false
	}
	unit := a.UnitPrice
	if unit == 0 && a.Buyout > 0 {
		unit = a.Buyout / int64(a.Quantity)
	}
	if unit <= 0 {
		return market.Listing{}, false
	}
	timeLeft, err := market.ParseTimeLeft(a.TimeLeft)
	if err != nil {
		return market.Listing{}, false
	}
	return market.Listing{
		AuctionID: a.ID,
		ItemID:    a.Item.ID,
		UnitPrice: market.Money(unit),
		Quantity:  a.Quantity,
		TimeLeft:  timeLeft,
	}, true
}

// Snapshot downloads the regular and commodity listings of one auction
// house and merges them into a single snapshot. rulesetID only selects the
// URL path; every ruleset serves the same data for a given house.
func (c *Client) Snapshot(ctx context.Context, rulesetID int, house market.House) (market.Snapshot, error) {
	base := fmt.Sprintf("/data/wow/ruleset/%d/auctions/%d", rulesetID, house.ID)
	query := url.Values{"namespace": {c.namespace("dynamic")}}

	snap := market.Snapshot{House: house}
	for _, path := range []string{base, base + "/commodities"} {
		var body auctionsResponse
		modified, err := c.getJSON(ctx, path, query, &body)
		if errors.Is(err, ErrNotFound) && path != base {
			continue // houses without commodities answer 404
		}
		if err != nil {
			return market.Snapshot{}, err
		}
		if modified.After(snap.TakenAt) {
			snap.TakenAt = modified
		}
		for _, a := range body.Auctions {
			if l, ok := a.toListing(); ok {
				snap.Listings = append(snap.Listings, l)
			}
		}
	}
	if snap.TakenAt.IsZero() {
		snap.TakenAt = time.Now()
	}
	snap.TakenAt = snap.TakenAt.UTC()
	return snap, nil
}
