// Package catalog resolves item IDs to localized names and vendor prices,
// caching results so each item is fetched from the API only once.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// Entry is a cached lookup result. Found is false when the API did not
// know the item; such entries are retried after a while.
type Entry struct {
	Item      market.Item
	Found     bool
	CheckedAt time.Time
}

// Cache persists entries per locale.
type Cache interface {
	Items(ctx context.Context, ids []int, locale string) (map[int]Entry, error)
	SaveItems(ctx context.Context, entries []Entry, locale string) error
}

// Source looks items up remotely.
type Source interface {
	Item(ctx context.Context, id int, locale string) (market.Item, error)
}

// ErrNotFound must be wrapped by a Source when an item does not exist.
// The Blizzard client's ErrNotFound is adapted to this in the wiring code.
var ErrNotFound = errors.New("item not found")

// Options configure a Catalog.
type Options struct {
	Locale     string
	RetryAfter time.Duration // how long to wait before retrying unknown items
	// MaxPerRun caps the lookups of one Refresh so a fresh database fills
	// its names over several runs instead of in one burst. 0 = no cap.
	MaxPerRun int
	Now       func() time.Time
}

// Catalog combines a cache with a remote source.
type Catalog struct {
	cache  Cache
	source Source
	opts   Options
}

// New creates a Catalog.
func New(cache Cache, source Source, opts Options) *Catalog {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Catalog{cache: cache, source: source, opts: opts}
}

// Locale returns the language names are resolved in.
func (c *Catalog) Locale() string { return c.opts.Locale }

// Lookup returns the cached items. Unknown items are absent from the map.
func (c *Catalog) Lookup(ctx context.Context, ids []int) (map[int]market.Item, error) {
	entries, err := c.cache.Items(ctx, ids, c.opts.Locale)
	if err != nil {
		return nil, err
	}
	items := make(map[int]market.Item, len(entries))
	for id, e := range entries {
		if e.Found {
			items[id] = e.Item
		}
	}
	return items, nil
}

// RefreshResult tells how many items a Refresh looked up and how many
// still wait for a later run.
type RefreshResult struct {
	Fetched int
	Pending int
}

// Refresh looks up items that are not cached yet, or that were not found
// longer than RetryAfter ago, at most MaxPerRun of them. Lookups run one
// after another and stop at the first error other than "not found"; that
// error is returned and the remaining items stay pending.
func (c *Catalog) Refresh(ctx context.Context, ids []int) (RefreshResult, error) {
	cached, err := c.cache.Items(ctx, ids, c.opts.Locale)
	if err != nil {
		return RefreshResult{}, err
	}
	now := c.opts.Now()
	var missing []int
	for _, id := range ids {
		e, ok := cached[id]
		if !ok || (!e.Found && now.Sub(e.CheckedAt) >= c.opts.RetryAfter) {
			missing = append(missing, id)
		}
	}
	batch := missing
	if c.opts.MaxPerRun > 0 && len(batch) > c.opts.MaxPerRun {
		batch = batch[:c.opts.MaxPerRun]
	}

	entries, fetchErr := c.fetch(ctx, batch, now)
	if len(entries) > 0 {
		if err := c.cache.SaveItems(ctx, entries, c.opts.Locale); err != nil {
			return RefreshResult{}, err
		}
	}
	return RefreshResult{Fetched: len(entries), Pending: len(missing) - len(entries)}, fetchErr
}

func (c *Catalog) fetch(ctx context.Context, ids []int, now time.Time) ([]Entry, error) {
	var entries []Entry
	for _, id := range ids {
		item, err := c.source.Item(ctx, id, c.opts.Locale)
		switch {
		case err == nil:
			entries = append(entries, Entry{Item: item, Found: true, CheckedAt: now})
		case errors.Is(err, ErrNotFound):
			entries = append(entries, Entry{Item: market.Item{ID: id}, CheckedAt: now})
		default:
			return entries, fmt.Errorf("look up item %d: %w", id, err)
		}
	}
	return entries, nil
}
