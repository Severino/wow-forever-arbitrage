package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/app"
	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/blizzard"
	"github.com/Severino/wow-forever-arbitrage/internal/catalog"
	"github.com/Severino/wow-forever-arbitrage/internal/config"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/storage"
)

// httpTimeout is generous because the busiest houses return about 9 MB.
const httpTimeout = 2 * time.Minute

// BuildServices wires the real implementations together. It is the only
// place that knows every concrete type.
func BuildServices(cfg config.Config) (*Services, error) {
	logFile, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	logger := slog.New(slog.NewTextHandler(logFile, nil))

	store, err := storage.Open(cfg.Database)
	if err != nil {
		logFile.Close()
		return nil, err
	}

	httpClient := &http.Client{
		Timeout:   httpTimeout,
		Transport: &blizzard.LoggingTransport{Base: http.DefaultTransport, Logger: logger},
	}
	tokens := blizzard.NewTokenSource(httpClient, cfg.Blizzard.TokenURL, cfg.Blizzard.ClientID, cfg.Blizzard.ClientSecret)
	api := blizzard.NewClient(httpClient, tokens, blizzard.Options{
		Region:          cfg.Region,
		BaseURL:         cfg.Blizzard.APIURL,
		RequestInterval: cfg.RequestInterval(),
	})

	items := catalog.New(store, itemSource{api}, catalog.Options{
		Locale:     cfg.Locale,
		RetryAfter: cfg.Collect.ItemRetryAfter,
		MaxPerRun:  cfg.Collect.MaxItemLookups,
	})
	houses := cfg.Houses()
	trading := cfg.TradingSettings()
	candidates := func(snaps []market.Snapshot) []int { return arbitrage.CandidateItems(snaps, trading) }

	svc := &Services{
		Collector: app.NewCollector(api, store, items, candidates, cfg.RulesetID(), houses, cfg.Sales.Window),
		Pinger:    api,
		Logger:    logger,
		Close: func() error {
			return errors.Join(store.Close(), logFile.Close())
		},
	}
	// Collecting works without a faction; listing opportunities needs one,
	// and the top command checks for it before building services.
	if settings, err := cfg.ArbitrageSettings(); err == nil {
		svc.Opportunities = app.NewOpportunityService(store, items, arbitrage.NewFinder(settings), houses, cfg.Sales.Window)
	}
	return svc, nil
}

// itemSource adapts the Blizzard client to catalog.Source by translating
// its not-found error.
type itemSource struct {
	api *blizzard.Client
}

func (s itemSource) Item(ctx context.Context, id int, locale string) (market.Item, error) {
	item, err := s.api.Item(ctx, id, locale)
	if errors.Is(err, blizzard.ErrNotFound) {
		return market.Item{}, catalog.ErrNotFound
	}
	return item, err
}
