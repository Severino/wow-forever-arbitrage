package blizzard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// fakeAPI serves a token endpoint and a configurable set of JSON routes.
type fakeAPI struct {
	server      *httptest.Server
	tokenCalls  atomic.Int32
	routes      map[string]string // path -> JSON body
	lastQuery   map[string]string
	rejectToken string // a token the API answers 401 for
	modified    time.Time
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{routes: map[string]string{}, lastQuery: map[string]string{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/token" {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "id" || secret != "secret" || r.FormValue("grant_type") != "client_credentials" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		n := f.tokenCalls.Add(1)
		fmt.Fprintf(w, `{"access_token":"tok%d","expires_in":3600}`, n)
		return
	}
	auth := r.Header.Get("Authorization")
	if auth == "Bearer "+f.rejectToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, ok := f.routes[r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.lastQuery[r.URL.Path] = r.URL.RawQuery
	if !f.modified.IsZero() {
		w.Header().Set("Last-Modified", f.modified.Format(http.TimeFormat))
	}
	fmt.Fprint(w, body)
}

func (f *fakeAPI) client() *Client {
	tokens := NewTokenSource(f.server.Client(), f.server.URL+"/token", "id", "secret")
	return NewClient(f.server.Client(), tokens, Options{Region: "eu", BaseURL: f.server.URL, RequestInterval: time.Microsecond})
}

func TestSnapshotMergesAuctionsAndCommodities(t *testing.T) {
	api := newFakeAPI(t)
	api.modified = time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	api.routes["/data/wow/ruleset/2/auctions/111"] = `{"auctions":[
		{"id":1,"item":{"id":2589},"buyout":500,"quantity":5,"time_left":"LONG"},
		{"id":2,"item":{"id":2589},"bid":10,"quantity":1,"time_left":"SHORT"},
		{"id":3,"item":{"id":4306},"buyout":900,"quantity":1,"time_left":"BOGUS"}
	]}`
	api.routes["/data/wow/ruleset/2/auctions/111/commodities"] = `{"auctions":[
		{"id":10,"item":{"id":2770},"unit_price":25,"quantity":200,"time_left":"VERY_LONG"}
	]}`

	snap, err := api.client().Snapshot(context.Background(), 2, market.House{ID: 111, Faction: market.Alliance})
	if err != nil {
		t.Fatal(err)
	}
	want := []market.Listing{
		{AuctionID: 1, ItemID: 2589, UnitPrice: 100, Quantity: 5, TimeLeft: market.Long},
		{AuctionID: 10, ItemID: 2770, UnitPrice: 25, Quantity: 200, TimeLeft: market.VeryLong},
	}
	if len(snap.Listings) != len(want) {
		t.Fatalf("got %d listings, want %d: %+v", len(snap.Listings), len(want), snap.Listings)
	}
	for i := range want {
		if snap.Listings[i] != want[i] {
			t.Errorf("listing %d = %+v, want %+v", i, snap.Listings[i], want[i])
		}
	}
	if !snap.TakenAt.Equal(api.modified) {
		t.Errorf("TakenAt = %v, want %v", snap.TakenAt, api.modified)
	}
	if q := api.lastQuery["/data/wow/ruleset/2/auctions/111"]; q != "namespace=dynamic-forever-eu" {
		t.Errorf("query = %q", q)
	}
}

func TestSnapshotToleratesMissingCommodities(t *testing.T) {
	api := newFakeAPI(t)
	api.routes["/data/wow/ruleset/2/auctions/112"] = `{}`
	before := time.Now()
	snap, err := api.client().Snapshot(context.Background(), 2, market.House{ID: 112})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Listings) != 0 {
		t.Errorf("expected no listings, got %d", len(snap.Listings))
	}
	if snap.TakenAt.Before(before.Add(-time.Second)) {
		t.Errorf("TakenAt should default to now, got %v", snap.TakenAt)
	}
}

func TestSnapshotReportsErrors(t *testing.T) {
	api := newFakeAPI(t)
	_, err := api.client().Snapshot(context.Background(), 2, market.House{ID: 999})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestItem(t *testing.T) {
	api := newFakeAPI(t)
	api.routes["/data/wow/item/2589"] = `{"id":2589,"name":"Leinenstoff","sell_price":13}`
	item, err := api.client().Item(context.Background(), 2589, "de_DE")
	if err != nil {
		t.Fatal(err)
	}
	if item != (market.Item{ID: 2589, Name: "Leinenstoff", VendorPrice: 13}) {
		t.Errorf("item = %+v", item)
	}
	if q := api.lastQuery["/data/wow/item/2589"]; q != "locale=de_DE&namespace=static-forever-eu" {
		t.Errorf("query = %q", q)
	}
	if _, err := api.client().Item(context.Background(), 1, "de_DE"); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestTokenIsCachedAndRefreshedOn401(t *testing.T) {
	api := newFakeAPI(t)
	api.routes["/data/wow/item/1"] = `{"id":1,"name":"x"}`
	c := api.client()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := c.Item(ctx, 1, "de_DE"); err != nil {
			t.Fatal(err)
		}
	}
	if n := api.tokenCalls.Load(); n != 1 {
		t.Fatalf("token requested %d times, want 1", n)
	}

	api.rejectToken = "tok1"
	if _, err := c.Item(ctx, 1, "de_DE"); err != nil {
		t.Fatalf("expected retry with fresh token to succeed: %v", err)
	}
	if n := api.tokenCalls.Load(); n != 2 {
		t.Errorf("token requested %d times, want 2", n)
	}
}

func TestTokenExpiry(t *testing.T) {
	api := newFakeAPI(t)
	ts := NewTokenSource(api.server.Client(), api.server.URL+"/token", "id", "secret")
	now := time.Now()
	ts.now = func() time.Time { return now }
	ctx := context.Background()
	if _, err := ts.Token(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	tok, err := ts.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok != "tok2" {
		t.Errorf("expected refreshed token, got %q", tok)
	}
}

func TestTokenBadCredentials(t *testing.T) {
	api := newFakeAPI(t)
	ts := NewTokenSource(api.server.Client(), api.server.URL+"/token", "id", "wrong")
	if _, err := ts.Token(context.Background()); err == nil {
		t.Error("expected error for bad credentials")
	}
}

func TestRateLimitStopsAllFurtherRequests(t *testing.T) {
	var apiCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"access_token":"t","expires_in":3600}`)
			return
		}
		apiCalls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	tokens := NewTokenSource(srv.Client(), srv.URL+"/token", "id", "secret")
	c := NewClient(srv.Client(), tokens, Options{Region: "eu", BaseURL: srv.URL, RequestInterval: time.Microsecond})

	_, err := c.Item(context.Background(), 1, "de_DE")
	var rl *RateLimitError
	if !errors.Is(err, ErrRateLimited) || !errors.As(err, &rl) || !rl.Fatal() || rl.RetryAfter != "60" {
		t.Fatalf("expected a fatal rate limit error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Retry-After 60") {
		t.Errorf("message = %q", err.Error())
	}

	_, err = c.Snapshot(context.Background(), 2, market.House{ID: 111})
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("later calls must fail with the rate limit, got %v", err)
	}
	if n := apiCalls.Load(); n != 1 {
		t.Errorf("API was called %d times, want exactly 1", n)
	}
}

func TestUnexpectedStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"access_token":"t","expires_in":3600}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	tokens := NewTokenSource(srv.Client(), srv.URL+"/token", "id", "secret")
	c := NewClient(srv.Client(), tokens, Options{Region: "eu", BaseURL: srv.URL})
	_, err := c.Item(context.Background(), 1, "de_DE")
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrRateLimited) {
		t.Errorf("expected a plain status error, got %v", err)
	}
}

func TestLoggingTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			fmt.Fprint(w, `{"access_token":"secret-token","expires_in":3600}`)
		case "/data/wow/item/1":
			fmt.Fprint(w, `{"id":1,"name":"x"}`)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	var logs strings.Builder
	httpClient := &http.Client{Transport: &LoggingTransport{Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
	tokens := NewTokenSource(httpClient, srv.URL+"/token", "id", "client-secret")
	c := NewClient(httpClient, tokens, Options{Region: "eu", BaseURL: srv.URL, RequestInterval: time.Microsecond})
	if _, err := c.Item(context.Background(), 1, "de_DE"); err != nil {
		t.Fatal(err)
	}
	c.Item(context.Background(), 2, "de_DE")

	out := logs.String()
	for _, want := range []string{"path=/token", "path=/data/wow/item/1", "status=200", "query=\"locale=de_DE&namespace=static-forever-eu\"", "status=429", "level=WARN"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret") {
		t.Errorf("credentials must never be logged:\n%s", out)
	}

	failing := &http.Client{Transport: &LoggingTransport{Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
	if _, err := failing.Get("http://127.0.0.1:1/unreachable"); err == nil {
		t.Fatal("expected a connection error")
	}
	if !strings.Contains(logs.String(), "api request failed") {
		t.Error("connection errors must be logged")
	}
}

func TestThrottleHonoursContext(t *testing.T) {
	th := newThrottle(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	if err := th.wait(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := th.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}

func TestDefaultBaseURL(t *testing.T) {
	c := NewClient(http.DefaultClient, nil, Options{Region: "us"})
	if c.baseURL != "https://us.api.blizzard.com" {
		t.Errorf("baseURL = %q", c.baseURL)
	}
	if c.namespace("static") != "static-forever-us" {
		t.Errorf("namespace = %q", c.namespace("static"))
	}
}

func TestPing(t *testing.T) {
	api := newFakeAPI(t)
	api.routes["/data/wow/ruleset/index"] = `{"rulesets":[]}`
	c := api.client()
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if q := api.lastQuery["/data/wow/ruleset/index"]; q != "namespace=dynamic-forever-eu" {
		t.Errorf("query = %q", q)
	}
	delete(api.routes, "/data/wow/ruleset/index")
	if err := c.Ping(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected the API error, got %v", err)
	}
}
