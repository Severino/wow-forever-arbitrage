package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultsAreValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Locale != "de_DE" {
		t.Errorf("default locale = %q, want de_DE", c.Locale)
	}
	houses := c.Houses()
	if houses[0] != (market.House{ID: 111, Faction: market.Alliance}) ||
		houses[1] != (market.House{ID: 114, Faction: market.Horde}) ||
		houses[2] != (market.House{ID: 117, Faction: market.Neutral}) {
		t.Errorf("houses = %+v", houses)
	}
	if c.RulesetID() != 2 {
		t.Errorf("ruleset id = %d", c.RulesetID())
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml"), true); err != nil {
		t.Errorf("optional missing file: %v", err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml"), false); err == nil {
		t.Error("required missing file should fail")
	}
}

func TestLoadOverridesDefaults(t *testing.T) {
	t.Setenv(EnvClientID, "env-id")
	t.Setenv(EnvClientSecret, "")
	t.Setenv(EnvFaction, "")
	path := writeFile(t, `
region: us
locale: en_US
ruleset: rp-pvp
blizzard:
  client_id: file-id
  client_secret: file-secret
houses:
  neutral: 200
trading:
  undercut: 5c
  min_profit: 1g 50s
  faction: Horde
  demand_horizon: 48h
  post_duration: 8h
sales:
  window: 24h
`)
	c, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Region != "us" || c.Locale != "en_US" || c.RulesetID() != 15 {
		t.Errorf("basic fields not loaded: %+v", c)
	}
	if c.Blizzard.ClientID != "env-id" || c.Blizzard.ClientSecret != "file-secret" {
		t.Errorf("credentials = %q / %q", c.Blizzard.ClientID, c.Blizzard.ClientSecret)
	}
	if h := c.Houses(); h[0].ID != 123 || h[2].ID != 200 {
		t.Errorf("houses = %+v", h)
	}
	if c.Sales.Window != 24*time.Hour {
		t.Errorf("window = %v", c.Sales.Window)
	}

	s, err := c.ArbitrageSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.Undercut != 5 || s.MinProfit != 150*market.Silver || s.Faction != market.Horde || s.DemandHorizonDays != 2 {
		t.Errorf("settings = %+v", s)
	}
	if s.Fees.Houses[market.Neutral].DepositRate != 1.0 || s.Fees.Houses[market.Horde].Cut != 0.05 {
		t.Errorf("fees = %+v", s.Fees)
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]func(c *Config){
		"region":        func(c *Config) { c.Region = "cn" },
		"locale":        func(c *Config) { c.Locale = "de" },
		"ruleset":       func(c *Config) { c.Ruleset = "pve" },
		"database":      func(c *Config) { c.Database = "" },
		"missing fees":  func(c *Config) { delete(c.Fees, "horde") },
		"cut":           func(c *Config) { c.Fees["alliance"] = HouseFees{Cut: 1, Deposit: c.Fees["alliance"].Deposit} },
		"post duration": func(c *Config) { c.Trading.PostDuration = "12h" },
		"faction":       func(c *Config) { c.Trading.Faction = "blackwater" },
		"window":        func(c *Config) { c.Sales.Window = 0 },
		"log file":      func(c *Config) { c.LogFile = "" },
		"rate":          func(c *Config) { c.Blizzard.RequestsPerSecond = 100 },
		"lookups":       func(c *Config) { c.Collect.MaxItemLookups = -1 },
	}
	for name, mutate := range cases {
		c := Default()
		c.Fees = map[string]HouseFees{}
		for k, v := range Default().Fees {
			c.Fees[k] = v
		}
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestInvalidYAML(t *testing.T) {
	if _, err := Load(writeFile(t, "trading:\n  min_profit: lots\n"), false); err == nil {
		t.Error("expected money parse error")
	}
	if _, err := Load(writeFile(t, "region: [\n"), false); err == nil {
		t.Error("expected yaml syntax error")
	}
}

func TestRequireCredentials(t *testing.T) {
	c := Default()
	err := c.RequireCredentials()
	if err == nil || !strings.Contains(err.Error(), EnvClientID) {
		t.Errorf("expected helpful error, got %v", err)
	}
	c.Blizzard.ClientID, c.Blizzard.ClientSecret = "a", "b"
	if err := c.RequireCredentials(); err != nil {
		t.Error(err)
	}
}

// The example file documents the defaults, so it must stay in sync.
func TestExampleConfigMatchesDefaults(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	t.Setenv(EnvFaction, "")
	c, err := Load("../../config.example.yaml", false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Errorf("config.example.yaml differs from Default():\n%+v\n%+v", c, Default())
	}
}

func TestHomeFactionRequired(t *testing.T) {
	c := Default()
	if _, err := c.ArbitrageSettings(); err == nil {
		t.Error("settings without a faction should fail")
	}
	t.Setenv(EnvFaction, "Alliance")
	c, err := Load(filepath.Join(t.TempDir(), "none.yaml"), true)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := c.HomeFaction(); err != nil || f != market.Alliance {
		t.Errorf("HomeFaction = %v, %v", f, err)
	}
}

func TestRequestInterval(t *testing.T) {
	c := Default()
	if c.RequestInterval() != 100*time.Millisecond {
		t.Errorf("default interval = %v, want 100ms (10/s)", c.RequestInterval())
	}
	c.Blizzard.RequestsPerSecond = 4
	if c.RequestInterval() != 250*time.Millisecond {
		t.Errorf("interval = %v", c.RequestInterval())
	}
	if s := c.TradingSettings(); s.Fees.Houses[market.Neutral].Cut != 0.15 {
		t.Errorf("trading settings = %+v", s)
	}
}
