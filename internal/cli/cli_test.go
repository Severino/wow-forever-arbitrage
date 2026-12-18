package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/app"
	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/config"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

var now = time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)

type fakeCollector struct {
	calls  int
	err    error
	report app.CollectReport
}

func (f *fakeCollector) Collect(context.Context) (app.CollectReport, error) {
	f.calls++
	return f.report, f.err
}

type fakePinger struct {
	calls int
	err   error
}

func (f *fakePinger) Ping(context.Context) error {
	f.calls++
	return f.err
}

type fakeFinder struct {
	lastQuery app.Query
	result    app.Result
	err       error
}

func (f *fakeFinder) Top(_ context.Context, q app.Query) (app.Result, error) {
	f.lastQuery = q
	return f.result, f.err
}

type harness struct {
	cli       *CLI
	out, err  bytes.Buffer
	logs      bytes.Buffer
	collector *fakeCollector
	finder    *fakeFinder
	pinger    *fakePinger
	built     config.Config
	closed    bool
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv(config.EnvClientID, "")
	t.Setenv(config.EnvClientSecret, "")
	t.Setenv(config.EnvFaction, "alliance")
	t.Chdir(t.TempDir()) // no config.yaml in the working directory
	h := &harness{collector: &fakeCollector{}, finder: &fakeFinder{}, pinger: &fakePinger{}}
	h.cli = &CLI{
		Stdout: &h.out,
		Stderr: &h.err,
		Now:    func() time.Time { return now },
		Build: func(cfg config.Config) (*Services, error) {
			h.built = cfg
			return &Services{
				Collector:     h.collector,
				Pinger:        h.pinger,
				Opportunities: h.finder,
				Logger:        slog.New(slog.NewTextHandler(&h.logs, nil)),
				Close:         func() error { h.closed = true; return nil },
			}, nil
		},
	}
	return h
}

func (h *harness) run(args ...string) int {
	return h.cli.Run(context.Background(), args)
}

func sampleResult(hasDemand bool) app.Result {
	return app.Result{
		Matched:       5,
		HasDemandData: hasDemand,
		Houses: []app.HouseStatus{
			{Faction: market.Alliance, HouseID: 111, TakenAt: now.Add(-20 * time.Minute), Listings: 1200},
			{Faction: market.Neutral, HouseID: 117, TakenAt: now.Add(-5 * time.Hour), Listings: 300},
		},
		Rows: []app.Row{{
			ItemName: "Schwarzer Lotus",
			Opportunity: arbitrage.Opportunity{
				ItemID: 13468, Kind: arbitrage.Export, Buy: market.Alliance, Sell: market.Neutral, Reference: market.Horde, Units: 3,
				AvgBuyPrice: 50 * market.Gold, SellPrice: 80 * market.Gold, UnitProfit: 18 * market.Gold,
				SellHouseLow: 70 * market.Gold, UndercutRisk: hasDemand,
				TotalProfit: 54 * market.Gold, SalesPerDay: 2.5, DemandKnown: hasDemand, DailyProfit: 45 * market.Gold,
			},
			ROI: 0.36,
		}},
	}
}

func TestTopPrintsTable(t *testing.T) {
	h := newHarness(t)
	h.finder.result = sampleResult(true)

	if code := h.run("top", "-filter", "lotus", "-limit", "5", "-sort", "roi", "-type", "export"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	out := h.out.String()
	for _, want := range []string{
		"Schwarzer Lotus", "│ Export │", "50g 00s 00c", "⚠ 70g 00s 00c", "36%", "2.5", "45g 00s 00c",
		"Export: buy in Alliance, list in Blackwater just below the Horde price",
		"Import: buy in Blackwater, sell in Alliance", "⚠ Blackwater already lists below your price",
		"Showing 1 of 5 opportunities, ranked by return on investment.",
		"data from 20m ago", "5h 00m ago  (stale, run collect)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	q := h.finder.lastQuery
	if q.Limit != 5 || q.SortBy != arbitrage.ByROI || q.Kind != arbitrage.Export || !q.NameFilter.MatchString("Schwarzer LOTUS") {
		t.Errorf("query = %+v", q)
	}
	if h.built.Locale != "de_DE" || !h.closed {
		t.Errorf("expected default config and closed services")
	}
	if h.collector.calls != 0 {
		t.Error("top must not collect without -refresh")
	}
}

func TestTopWithoutDemandExplainsFallback(t *testing.T) {
	h := newHarness(t)
	h.finder.result = sampleResult(false)
	if code := h.run("top"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	out := h.out.String()
	if !strings.Contains(out, "ranked by total profit") || !strings.Contains(out, "Sales history is still being collected") {
		t.Errorf("missing fallback notice:\n%s", out)
	}
	if !strings.Contains(out, "│        – │          – │") {
		t.Errorf("unknown demand should show dashes:\n%s", out)
	}
	if strings.Contains(out, "⚠") || !strings.Contains(out, "│    70g 00s 00c │") {
		t.Errorf("no warning expected without undercut risk:\n%s", out)
	}
}

func TestTopEmptyResult(t *testing.T) {
	h := newHarness(t)
	if code := h.run("top"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.out.String(), "No profitable opportunities found.") {
		t.Errorf("output: %s", h.out.String())
	}
}

func TestTopJSON(t *testing.T) {
	h := newHarness(t)
	h.finder.result = sampleResult(true)
	if code := h.run("top", "-json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var decoded struct {
		Opportunities []map[string]any `json:"opportunities"`
	}
	if err := json.Unmarshal(h.out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, h.out.String())
	}
	row := decoded.Opportunities[0]
	if row["item_name"] != "Schwarzer Lotus" || row["sell_house"] != "blackwater" || row["kind"] != "export" || row["unit_profit"] != float64(180000) {
		t.Errorf("row = %v", row)
	}
}

func TestTopRefreshCollectsFirst(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	h.collector.err = errors.New("neutral house down")
	if code := h.run("top", "-refresh"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if h.collector.calls != 1 || !strings.Contains(h.err.String(), "continuing with the data") {
		t.Errorf("calls=%d stderr=%s", h.collector.calls, h.err.String())
	}
}

func TestTopErrors(t *testing.T) {
	cases := map[string][]string{
		"bad regex": {"top", "-filter", "("},
		"bad sort":  {"top", "-sort", "luck"},
		"bad limit": {"top", "-limit", "-1"},
		"bad flag":  {"top", "-nope"},
		"bad type":  {"top", "-type", "smuggle"},
	}
	for name, args := range cases {
		h := newHarness(t)
		if code := h.run(args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}

	h := newHarness(t)
	h.finder.err = app.ErrNoData
	if code := h.run("top"); code != 1 || !strings.Contains(h.err.String(), "run the collect command") {
		t.Errorf("exit %d: %s", code, h.err.String())
	}

	h = newHarness(t)
	t.Setenv(config.EnvFaction, "")
	if code := h.run("top"); code != 1 || !strings.Contains(h.err.String(), "-faction alliance|horde") {
		t.Errorf("missing faction: exit %d: %s", code, h.err.String())
	}
	if code := h.run("top", "-faction", "horde"); code != 0 || h.built.Trading.Faction != "horde" {
		t.Errorf("-faction flag: exit %d, faction %q", code, h.built.Trading.Faction)
	}

	h = newHarness(t)
	if code := h.run("top", "-refresh"); code != 1 || !strings.Contains(h.err.String(), "BLIZZARD_CLIENT_ID") {
		t.Errorf("refresh without credentials: exit %d: %s", code, h.err.String())
	}
}

func TestCollect(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	h.collector.report = app.CollectReport{
		Houses: []app.HouseReport{
			{House: market.House{ID: 111, Faction: market.Alliance}, Listings: 10, UnitsSold: 4},
			{House: market.House{ID: 114, Faction: market.Horde}, Unchanged: true, TakenAt: now},
			{House: market.House{ID: 117, Faction: market.Neutral}, Err: errors.New("x")},
		},
		ItemsFetched: 7,
		ItemsPending: 3,
		ItemsErr:     errors.New("rate limited"),
	}
	h.collector.err = errors.New("neutral failed")
	if code := h.run("collect"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	out := h.out.String()
	for _, want := range []string{"10 listings, 4 units sold", "no new data since", "117: failed", "looked up 7 item names, 3 left for later runs", "will be retried"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCollectWatchStopsOnCancel(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := h.cli.Run(ctx, []string{"collect", "-watch"}); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if h.collector.calls != 1 || !strings.Contains(h.out.String(), "next collection in 30m0s") {
		t.Errorf("calls=%d out=%s", h.collector.calls, h.out.String())
	}
}

func TestCollectRequiresCredentials(t *testing.T) {
	h := newHarness(t)
	if code := h.run("collect"); code != 1 || h.collector.calls != 0 {
		t.Errorf("exit %d, calls %d", code, h.collector.calls)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"top", "-h"}} {
		h := newHarness(t)
		if code := h.run(args...); code != 0 || !strings.Contains(h.out.String(), "Usage:") {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	for _, args := range [][]string{{}, {"dance"}, {"-unknown"}} {
		h := newHarness(t)
		if code := h.run(args...); code != 2 || !strings.Contains(h.err.String(), "Usage:") {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestConfigFlag(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "custom.yaml")
	if err := os.WriteFile(path, []byte("locale: en_GB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("-config", path, "top"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if h.built.Locale != "en_GB" {
		t.Errorf("locale = %q", h.built.Locale)
	}

	h = newHarness(t)
	if code := h.run("-config", "missing.yaml", "top"); code != 1 {
		t.Errorf("explicit missing config should fail, exit %d", code)
	}
}

func TestFormatAge(t *testing.T) {
	cases := map[time.Duration]string{
		10 * time.Second:             "<1m",
		42 * time.Minute:             "42m",
		26*time.Hour + 5*time.Minute: "26h 05m",
	}
	for d, want := range cases {
		if got := formatAge(d); got != want {
			t.Errorf("formatAge(%v) = %q, want %q", d, got, want)
		}
	}
}

// rateLimited mimics the Blizzard client's 429 error.
type rateLimited struct{}

func (rateLimited) Error() string { return "429 Too Many Requests" }
func (rateLimited) Fatal() bool   { return true }

func TestCollectTerminatesOnRateLimit(t *testing.T) {
	for _, args := range [][]string{{"collect"}, {"collect", "-watch"}} {
		h := newHarness(t)
		t.Setenv(config.EnvClientID, "id")
		t.Setenv(config.EnvClientSecret, "secret")
		h.collector.err = fmt.Errorf("Alliance house 111: %w", rateLimited{})
		if code := h.run(args...); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
		if h.collector.calls != 1 {
			t.Errorf("%v: collected %d times, want 1", args, h.collector.calls)
		}
		if !strings.Contains(h.logs.String(), "terminating") || !strings.Contains(h.err.String(), "terminating") {
			t.Errorf("%v: termination must be logged and shown\nlog: %s\nstderr: %s", args, h.logs.String(), h.err.String())
		}
	}
}

func TestTopRefreshTerminatesOnRateLimit(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	h.collector.err = rateLimited{}
	if code := h.run("top", "-refresh"); code != 1 || h.finder.lastQuery.SortBy != "" {
		t.Errorf("exit %d; top must not run after a rate limit", code)
	}
}

func TestCollectLogsReport(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	h.collector.report = app.CollectReport{Houses: []app.HouseReport{{House: market.House{ID: 111, Faction: market.Alliance}, Listings: 10}}}
	if code := h.run("collect"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"collect started", "house collected", "house=111", "collection finished"} {
		if !strings.Contains(h.logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, h.logs.String())
		}
	}
}

func TestIdleWaitsWithoutRequests(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := h.cli.Run(ctx, []string{"idle"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if h.collector.calls != 0 || !strings.Contains(h.out.String(), "no requests are sent") {
		t.Errorf("calls %d, out %q", h.collector.calls, h.out.String())
	}
}

func TestPing(t *testing.T) {
	h := newHarness(t)
	if code := h.run("ping"); code != 1 || h.pinger.calls != 0 {
		t.Errorf("ping without credentials: exit %d, calls %d", code, h.pinger.calls)
	}

	cases := []struct {
		err      error
		code     int
		out, log string
	}{
		{nil, 0, "OK:", "ping ok"},
		{rateLimited{}, 1, "still rate limited", "ping: still rate limited"},
		{errors.New("unexpected status 401"), 1, "ping failed", "ping failed"},
	}
	for _, tc := range cases {
		h := newHarness(t)
		t.Setenv(config.EnvClientID, "id")
		t.Setenv(config.EnvClientSecret, "secret")
		h.pinger.err = tc.err
		code := h.run("ping")
		if code != tc.code || h.pinger.calls != 1 {
			t.Errorf("%v: exit %d, calls %d", tc.err, code, h.pinger.calls)
		}
		if !strings.Contains(h.out.String()+h.err.String(), tc.out) || !strings.Contains(h.logs.String(), tc.log) {
			t.Errorf("%v: out %q err %q log %q", tc.err, h.out.String(), h.err.String(), h.logs.String())
		}
	}
}
