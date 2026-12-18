package blizzard

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

type itemResponse struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	SellPrice int64  `json:"sell_price"`
}

// Item looks up an item's localized name and vendor price. Many WoW Forever
// items are not served yet; those return an error wrapping ErrNotFound.
func (c *Client) Item(ctx context.Context, id int, locale string) (market.Item, error) {
	query := url.Values{
		"namespace": {c.namespace("static")},
		"locale":    {locale},
	}
	var body itemResponse
	if _, err := c.getJSON(ctx, fmt.Sprintf("/data/wow/item/%d", id), query, &body); err != nil {
		return market.Item{}, err
	}
	return market.Item{
		ID:          id,
		Name:        body.Name,
		VendorPrice: market.Money(body.SellPrice),
	}, nil
}
