package catalog

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

type memCache struct {
	entries map[int]Entry
	saved   int
}

func (m *memCache) Items(_ context.Context, ids []int, locale string) (map[int]Entry, error) {
	out := map[int]Entry{}
	for _, id := range ids {
		if e, ok := m.entries[id]; ok {
			out[id] = e
		}
	}
	return out, nil
}

func (m *memCache) SaveItems(_ context.Context, entries []Entry, locale string) error {
	for _, e := range entries {
		m.entries[e.Item.ID] = e
	}
	m.saved += len(entries)
	return nil
}

type fakeSource struct {
	mu     sync.Mutex
	items  map[int]string
	failOn int
	calls  []int
	locale string
}

func (f *fakeSource) Item(_ context.Context, id int, locale string) (market.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id)
	f.locale = locale
	if id == f.failOn {
		return market.Item{}, errors.New("boom")
	}
	name, ok := f.items[id]
	if !ok {
		return market.Item{}, ErrNotFound
	}
	return market.Item{ID: id, Name: name, VendorPrice: 5}, nil
}

func TestRefreshFetchesOnlyMissingItems(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cache := &memCache{entries: map[int]Entry{
		1: {Item: market.Item{ID: 1, Name: "Leinenstoff"}, Found: true, CheckedAt: now.Add(-time.Hour)},
		2: {Item: market.Item{ID: 2}, CheckedAt: now.Add(-time.Hour)},       // recently not found
		3: {Item: market.Item{ID: 3}, CheckedAt: now.Add(-100 * time.Hour)}, // retry due
	}}
	source := &fakeSource{items: map[int]string{3: "Kupfererz", 4: "Wollstoff"}}
	c := New(cache, source, Options{Locale: "de_DE", RetryAfter: 72 * time.Hour, Now: func() time.Time { return now }})

	res, err := c.Refresh(context.Background(), []int{1, 2, 3, 4, 5})
	if err != nil {
		t.Fatal(err)
	}
	if res != (RefreshResult{Fetched: 3}) {
		t.Errorf("result %+v, want 3 fetched (ids 3, 4, 5)", res)
	}
	if len(source.calls) != 3 || source.locale != "de_DE" {
		t.Errorf("calls = %v, locale = %q", source.calls, source.locale)
	}

	items, err := c.Lookup(context.Background(), []int{1, 2, 3, 4, 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[3].Name != "Kupfererz" || items[4].Name != "Wollstoff" || items[1].Name != "Leinenstoff" {
		t.Errorf("items = %+v", items)
	}
	if e := cache.entries[5]; e.Found || !e.CheckedAt.Equal(now) {
		t.Errorf("not-found entry should be cached: %+v", e)
	}

	res, err = c.Refresh(context.Background(), []int{1, 2, 3, 4, 5})
	if err != nil || res != (RefreshResult{}) {
		t.Errorf("second refresh = %+v, err %v", res, err)
	}
}

func TestRefreshStopsAtFirstErrorWithoutCachingIt(t *testing.T) {
	cache := &memCache{entries: map[int]Entry{}}
	source := &fakeSource{items: map[int]string{1: "a", 3: "c"}, failOn: 2}
	c := New(cache, source, Options{Locale: "en_US"})

	res, err := c.Refresh(context.Background(), []int{1, 2, 3})
	if err == nil {
		t.Fatal("expected error")
	}
	if res != (RefreshResult{Fetched: 1, Pending: 2}) {
		t.Errorf("result = %+v", res)
	}
	if len(source.calls) != 2 {
		t.Errorf("lookups must stop at the first error, calls = %v", source.calls)
	}
	if _, ok := cache.entries[2]; ok {
		t.Error("failed lookup must not be cached")
	}
	if c.Locale() != "en_US" {
		t.Errorf("locale = %q", c.Locale())
	}
}

func TestRefreshCapsLookupsPerRun(t *testing.T) {
	cache := &memCache{entries: map[int]Entry{}}
	source := &fakeSource{items: map[int]string{}}
	c := New(cache, source, Options{Locale: "de_DE", MaxPerRun: 2, RetryAfter: time.Hour})

	res, err := c.Refresh(context.Background(), []int{5, 6, 7, 8, 9})
	if err != nil || res != (RefreshResult{Fetched: 2, Pending: 3}) {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if len(source.calls) != 2 || source.calls[0] != 5 || source.calls[1] != 6 {
		t.Errorf("should look up the first ids in the given order, calls = %v", source.calls)
	}
	res, _ = c.Refresh(context.Background(), []int{5, 6, 7, 8, 9})
	if res != (RefreshResult{Fetched: 2, Pending: 1}) {
		t.Errorf("second run = %+v", res)
	}
}
