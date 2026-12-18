// Package catalog resolves item IDs to localized names and vendor prices,
// caching results so each item is fetched from the API only once.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"sync"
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
	Workers    int           // parallel lookups
	Now        func() time.Time
}

// Catalog combines a cache with a remote source.
type Catalog struct {
	cache  Cache
	source Source
	opts   Options
}

// New creates a Catalog.
func New(cache Cache, source Source, opts Options) *Catalog {
	if opts.Workers <= 0 {
		opts.Workers = 8
	}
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

// Refresh fetches every item that is not cached yet, or that was not found
// longer than RetryAfter ago. It returns how many items were fetched.
// Lookups that fail for reasons other than "not found" are skipped and
// retried next time; the first such error is returned.
func (c *Catalog) Refresh(ctx context.Context, ids []int) (int, error) {
	cached, err := c.cache.Items(ctx, ids, c.opts.Locale)
	if err != nil {
		return 0, err
	}
	now := c.opts.Now()
	var missing []int
	for _, id := range ids {
		e, ok := cached[id]
		if !ok || (!e.Found && now.Sub(e.CheckedAt) >= c.opts.RetryAfter) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}

	entries, fetchErr := c.fetch(ctx, missing, now)
	if err := c.cache.SaveItems(ctx, entries, c.opts.Locale); err != nil {
		return 0, err
	}
	return len(entries), fetchErr
}

func (c *Catalog) fetch(ctx context.Context, ids []int, now time.Time) ([]Entry, error) {
	jobs := make(chan int)
	var (
		mu       sync.Mutex
		entries  []Entry
		firstErr error
		wg       sync.WaitGroup
	)
	for w := 0; w < c.opts.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				item, err := c.source.Item(ctx, id, c.opts.Locale)
				mu.Lock()
				switch {
				case err == nil:
					entries = append(entries, Entry{Item: item, Found: true, CheckedAt: now})
				case errors.Is(err, ErrNotFound):
					entries = append(entries, Entry{Item: market.Item{ID: id}, CheckedAt: now})
				case firstErr == nil:
					firstErr = fmt.Errorf("look up item %d: %w", id, err)
				}
				mu.Unlock()
			}
		}()
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		jobs <- id
	}
	close(jobs)
	wg.Wait()
	return entries, firstErr
}
