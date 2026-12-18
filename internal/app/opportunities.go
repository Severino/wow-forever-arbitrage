package app

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
)

// ErrNoData is returned when nothing has been collected yet.
var ErrNoData = errors.New("no auction data collected yet; run the collect command first")

// MarketReader reads what the Collector stored.
type MarketReader interface {
	LatestSnapshot(ctx context.Context, house market.House) (market.Snapshot, bool, error)
	Observed(ctx context.Context, since time.Time) ([]sales.Observed, error)
	SalesSince(ctx context.Context, since time.Time) ([]sales.Total, error)
}

// ItemLookup resolves cached item data.
type ItemLookup interface {
	Lookup(ctx context.Context, ids []int) (map[int]market.Item, error)
}

// Query selects and orders opportunities.
type Query struct {
	NameFilter *regexp.Regexp // nil matches everything
	Kind       arbitrage.Kind // "" matches exports and imports
	SortBy     arbitrage.SortKey
	Limit      int // 0 means no limit
}

// Row is one opportunity together with its item. It is the shape a future
// HTTP API would serve as JSON.
type Row struct {
	ItemName string `json:"item_name"`
	arbitrage.Opportunity
	ROI float64 `json:"roi"`
}

// HouseStatus tells how fresh the data of a house is.
type HouseStatus struct {
	Faction  market.Faction `json:"faction"`
	HouseID  int            `json:"house_id"`
	TakenAt  time.Time      `json:"taken_at"`
	Listings int            `json:"listings"`
}

// Result is the answer to a Query.
type Result struct {
	Rows          []Row         `json:"opportunities"`
	Matched       int           `json:"matched"` // opportunities before the limit
	Houses        []HouseStatus `json:"houses"`
	HasDemandData bool          `json:"has_demand_data"`
}

// OpportunityService finds and ranks arbitrage opportunities.
type OpportunityService struct {
	market      MarketReader
	items       ItemLookup
	finder      *arbitrage.Finder
	houses      []market.House
	salesWindow time.Duration
}

// NewOpportunityService creates the service.
func NewOpportunityService(reader MarketReader, items ItemLookup, finder *arbitrage.Finder, houses []market.House, salesWindow time.Duration) *OpportunityService {
	return &OpportunityService{market: reader, items: items, finder: finder, houses: houses, salesWindow: salesWindow}
}

// Top returns the best opportunities matching the query.
func (s *OpportunityService) Top(ctx context.Context, q Query) (Result, error) {
	snapshots, statuses, newest, err := s.loadSnapshots(ctx)
	if err != nil {
		return Result{}, err
	}

	books := arbitrage.NewBooks(snapshots)
	ids := books.ItemIDs()
	items, err := s.items.Lookup(ctx, ids)
	if err != nil {
		return Result{}, err
	}
	ids = filterByName(ids, items, q.NameFilter)

	demand, err := s.demand(ctx, newest)
	if err != nil {
		return Result{}, err
	}

	ops := filterByKind(s.finder.Find(books, ids, demand, items), q.Kind)
	arbitrage.Rank(ops, q.SortBy)

	result := Result{Matched: len(ops), Houses: statuses, HasDemandData: demand.HasData()}
	if q.Limit > 0 && len(ops) > q.Limit {
		ops = ops[:q.Limit]
	}
	for _, o := range ops {
		result.Rows = append(result.Rows, Row{ItemName: displayName(items, o.ItemID), Opportunity: o, ROI: o.ROI()})
	}
	return result, nil
}

func (s *OpportunityService) loadSnapshots(ctx context.Context) ([]market.Snapshot, []HouseStatus, time.Time, error) {
	var snapshots []market.Snapshot
	var statuses []HouseStatus
	var newest time.Time
	for _, h := range s.houses {
		snap, ok, err := s.market.LatestSnapshot(ctx, h)
		if err != nil {
			return nil, nil, time.Time{}, err
		}
		if !ok {
			continue
		}
		snapshots = append(snapshots, snap)
		statuses = append(statuses, HouseStatus{Faction: h.Faction, HouseID: h.ID, TakenAt: snap.TakenAt, Listings: len(snap.Listings)})
		if snap.TakenAt.After(newest) {
			newest = snap.TakenAt
		}
	}
	if len(snapshots) == 0 {
		return nil, nil, time.Time{}, ErrNoData
	}
	return snapshots, statuses, newest, nil
}

func (s *OpportunityService) demand(ctx context.Context, now time.Time) (*sales.DemandModel, error) {
	since := now.Add(-s.salesWindow)
	totals, err := s.market.SalesSince(ctx, since)
	if err != nil {
		return nil, err
	}
	observed, err := s.market.Observed(ctx, since)
	if err != nil {
		return nil, err
	}
	return sales.NewDemandModel(totals, tracked(observed, s.houses)), nil
}

// tracked drops houses that are no longer configured, e.g. after switching
// the ruleset.
func tracked(observed []sales.Observed, houses []market.House) []sales.Observed {
	ids := map[int]bool{}
	for _, h := range houses {
		ids[h.ID] = true
	}
	var out []sales.Observed
	for _, o := range observed {
		if ids[o.House.ID] {
			out = append(out, o)
		}
	}
	return out
}

func filterByKind(ops []arbitrage.Opportunity, kind arbitrage.Kind) []arbitrage.Opportunity {
	if kind == "" {
		return ops
	}
	out := ops[:0]
	for _, o := range ops {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func filterByName(ids []int, items map[int]market.Item, filter *regexp.Regexp) []int {
	if filter == nil {
		return ids
	}
	var out []int
	for _, id := range ids {
		if filter.MatchString(displayName(items, id)) {
			out = append(out, id)
		}
	}
	return out
}

// displayName returns the item's name, or a placeholder for items the
// catalog does not know.
func displayName(items map[int]market.Item, id int) string {
	item, ok := items[id]
	if !ok {
		item.ID = id
	}
	return item.DisplayName()
}
