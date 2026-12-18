package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/config"
)

// battleNet is a minimal stand-in for the Battle.net API.
type battleNet struct {
	mu             sync.Mutex
	modified       time.Time
	houses         map[string]string // path -> auctions JSON
	count          int
	rateLimitAfter int // answer 429 once this many requests were served, 0 = never
}

func (b *battleNet) requests() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count
}

func (b *battleNet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.count++
	if b.rateLimitAfter > 0 && b.count > b.rateLimitAfter {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	switch {
	case r.URL.Path == "/token":
		fmt.Fprint(w, `{"access_token":"t","expires_in":86400}`)
	case r.URL.Path == "/data/wow/item/2589":
		if r.URL.Query().Get("locale") != "de_DE" {
			http.Error(w, "wrong locale", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"id":2589,"name":"Leinenstoff","sell_price":13}`)
	default:
		body, ok := b.houses[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Last-Modified", b.modified.Format(http.TimeFormat))
		fmt.Fprint(w, body)
	}
}

func (b *battleNet) set(modified time.Time, houses map[string]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.modified, b.houses = modified, houses
}

func auctions(entries ...string) string {
	return `{"auctions":[` + strings.Join(entries, ",") + `]}`
}

func auction(id, item, buyout, qty int, timeLeft string) string {
	return fmt.Sprintf(`{"id":%d,"item":{"id":%d},"buyout":%d,"quantity":%d,"time_left":%q}`, id, item, buyout, qty, timeLeft)
}

// TestEndToEnd drives the real wiring against a fake API: hourly
// collections, then a ranked table of Blackwater -> Alliance imports with
// German item names.
func TestEndToEnd(t *testing.T) {
	api := &battleNet{}
	server := httptest.NewServer(api)
	defer server.Close()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	logPath := filepath.Join(dir, "arbitrage.log")
	cfg := fmt.Sprintf("database: %s\nlog_file: %s\ntrading:\n  faction: alliance\nblizzard:\n  api_url: %s\n  token_url: %s/token\n  requests_per_second: 50\n",
		filepath.Join(dir, "data.db"), logPath, server.URL, server.URL)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	t.Setenv(config.EnvFaction, "")

	const base = "/data/wow/ruleset/2/auctions/"
	t1 := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	api.set(t1, map[string]string{
		base + "111": auctions(auction(2, 2589, 50000, 1, "VERY_LONG"), auction(3, 2589, 50000, 1, "VERY_LONG"), auction(6, 999, 50000, 1, "LONG")),
		base + "114": auctions(),
		base + "117": auctions(auction(1, 2589, 5000, 5, "VERY_LONG"), auction(5, 999, 10, 1, "LONG")),
	})

	var out, errOut bytes.Buffer
	c := &CLI{Stdout: &out, Stderr: &errOut, Build: BuildServices, Now: func() time.Time { return t1.Add(5 * time.Hour) }}
	run := func(args ...string) {
		t.Helper()
		out.Reset()
		errOut.Reset()
		if code := c.Run(context.Background(), append([]string{"-config", configPath}, args...)); code != 0 {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, out.String(), errOut.String())
		}
	}

	api.mu.Lock()
	api.houses["/data/wow/ruleset/index"] = `{"rulesets":[]}`
	api.mu.Unlock()
	run("ping")
	if !strings.Contains(out.String(), "OK:") {
		t.Errorf("ping: %s", out.String())
	}

	run("collect")
	if !strings.Contains(out.String(), "looked up 2 item names, 0 left for later runs") {
		t.Errorf("first collect:\n%s", out.String())
	}

	// Two quiet hours, then in the third hour both Alliance linen auctions
	// are gone: sold.
	for hour := 1; hour <= 2; hour++ {
		api.mu.Lock()
		api.modified = t1.Add(time.Duration(hour) * time.Hour)
		api.mu.Unlock()
		run("collect")
	}
	api.set(t1.Add(3*time.Hour), map[string]string{
		base + "111": auctions(auction(4, 2589, 50000, 1, "VERY_LONG"), auction(6, 999, 50000, 1, "LONG")),
		base + "114": auctions(),
		base + "117": auctions(auction(1, 2589, 5000, 5, "VERY_LONG"), auction(5, 999, 10, 1, "LONG")),
	})
	run("collect")
	if !strings.Contains(out.String(), "2 units sold") {
		t.Errorf("second collect:\n%s", out.String())
	}

	run("top")
	table := out.String()
	for _, want := range []string{"Leinenstoff", "Import", "Item #999", "16.0", "ranked by expected profit per day"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}
	// Linen sells (16/day) so it outranks the bigger but unsold item 999.
	if strings.Index(table, "Leinenstoff") > strings.Index(table, "Item #999") {
		t.Errorf("linen should rank first:\n%s", table)
	}

	run("top", "-filter", "^leinen")
	if strings.Contains(out.String(), "Item #999") || !strings.Contains(out.String(), "Leinenstoff") {
		t.Errorf("filter failed:\n%s", out.String())
	}

	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(logged), "msg=\"api request\""); n != api.requests() {
		t.Errorf("logged %d requests, server saw %d", n, api.requests())
	}
}

// TestEndToEndRateLimit checks that a 429 stops everything: no further
// request after it, a logged termination and a failing exit code.
func TestEndToEndRateLimit(t *testing.T) {
	api := &battleNet{rateLimitAfter: 2} // token + first auction request
	server := httptest.NewServer(api)
	defer server.Close()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	logPath := filepath.Join(dir, "arbitrage.log")
	cfg := fmt.Sprintf("database: %s\nlog_file: %s\nblizzard:\n  api_url: %s\n  token_url: %s/token\n  requests_per_second: 50\n",
		filepath.Join(dir, "data.db"), logPath, server.URL, server.URL)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvClientID, "id")
	t.Setenv(config.EnvClientSecret, "secret")
	api.set(time.Now(), map[string]string{"/data/wow/ruleset/2/auctions/111": auctions()})

	var out, errOut bytes.Buffer
	c := &CLI{Stdout: &out, Stderr: &errOut, Build: BuildServices, Now: time.Now}
	if code := c.Run(context.Background(), []string{"-config", configPath, "collect", "-watch"}); code != 1 {
		t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", code, out.String(), errOut.String())
	}
	if n := api.requests(); n != 3 {
		t.Errorf("server saw %d requests, want 3 (token, 111, then the 429 on 111/commodities)", n)
	}
	logged, _ := os.ReadFile(logPath)
	for _, want := range []string{"status=429", "terminating"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
	}
}
