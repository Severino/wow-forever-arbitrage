// Package config loads and validates the YAML configuration and translates
// it into the settings the other packages expect.
package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// Environment variables that override the file. Keeping the secret in the
// environment avoids committing it by accident.
const (
	EnvClientID     = "BLIZZARD_CLIENT_ID"
	EnvClientSecret = "BLIZZARD_CLIENT_SECRET"
	EnvFaction      = "ARBITRAGE_FACTION"
)

// Ruleset maps a WoW Forever ruleset to its API ID and auction houses.
type Ruleset struct {
	ID                       int
	Alliance, Horde, Neutral int
}

// Rulesets as observed on the API (not officially documented yet).
var Rulesets = map[string]Ruleset{
	"pvp":      {ID: 1, Alliance: 110, Horde: 113, Neutral: 116},
	"normal":   {ID: 2, Alliance: 111, Horde: 114, Neutral: 117},
	"rp":       {ID: 3, Alliance: 119, Horde: 120, Neutral: 121},
	"hardcore": {ID: 4, Alliance: 112, Horde: 115, Neutral: 118},
	"rp-pvp":   {ID: 15, Alliance: 123, Horde: 124, Neutral: 125},
}

var (
	regions = []string{"eu", "us", "kr", "tw"}
	locales = []string{"de_DE", "en_GB", "en_US", "es_ES", "es_MX", "fr_FR", "it_IT", "ko_KR", "pt_BR", "ru_RU", "zh_TW"}
)

// feeKeys are the keys of the fees section per house.
var feeKeys = map[market.Faction]string{market.Alliance: "alliance", market.Horde: "horde", market.Neutral: "neutral"}

// Money is a market.Money that can be written as "1g 50s" in YAML.
type Money market.Money

// UnmarshalYAML parses money strings and plain copper numbers.
func (m *Money) UnmarshalYAML(node *yaml.Node) error {
	v, err := market.ParseMoney(node.Value)
	if err != nil {
		return err
	}
	*m = Money(v)
	return nil
}

// HouseFees are the cut and the deposit rate per posting duration.
type HouseFees struct {
	Cut     float64            `yaml:"cut"`
	Deposit map[string]float64 `yaml:"deposit"`
}

// Config is the full configuration file.
type Config struct {
	Region   string `yaml:"region"`
	Locale   string `yaml:"locale"`
	Ruleset  string `yaml:"ruleset"`
	Database string `yaml:"database"`
	LogFile  string `yaml:"log_file"`

	Blizzard struct {
		ClientID     string `yaml:"client_id"`
		ClientSecret string `yaml:"client_secret"`
		// APIURL and TokenURL override the Battle.net endpoints, e.g. for
		// tests or a caching proxy. Leave empty for the official ones.
		APIURL   string `yaml:"api_url"`
		TokenURL string `yaml:"token_url"`
		// RequestsPerSecond throttles all API calls. Blizzard allows 100;
		// the default stays far below that.
		RequestsPerSecond float64 `yaml:"requests_per_second"`
	} `yaml:"blizzard"`

	// Houses overrides the auction house IDs of the ruleset (0 = default).
	HouseOverrides struct {
		Alliance int `yaml:"alliance"`
		Horde    int `yaml:"horde"`
		Neutral  int `yaml:"neutral"`
	} `yaml:"houses"`

	Trading struct {
		Undercut      Money         `yaml:"undercut"`
		MinProfit     Money         `yaml:"min_profit"`
		Faction       string        `yaml:"faction"`
		DemandHorizon time.Duration `yaml:"demand_horizon"`
		PostDuration  string        `yaml:"post_duration"`
	} `yaml:"trading"`

	Fees map[string]HouseFees `yaml:"fees"`

	Sales struct {
		Window time.Duration `yaml:"window"`
	} `yaml:"sales"`

	Collect struct {
		Interval       time.Duration `yaml:"interval"`
		ItemRetryAfter time.Duration `yaml:"item_retry_after"`
		MaxItemLookups int           `yaml:"max_item_lookups"`
	} `yaml:"collect"`
}

// Default returns the built-in configuration: EU, German names, Normal
// ruleset, and the in-game fees of WoW Forever.
func Default() Config {
	var c Config
	c.Region = "eu"
	c.Locale = "de_DE"
	c.Ruleset = "normal"
	c.Database = "arbitrage.db"
	c.LogFile = "arbitrage.log"
	c.Blizzard.RequestsPerSecond = 10
	c.Trading.Undercut = 1
	c.Trading.MinProfit = Money(10 * market.Silver)
	c.Trading.DemandHorizon = 24 * time.Hour
	c.Trading.PostDuration = "24h"
	factionDeposit := map[string]float64{"2h": 0.05, "8h": 0.20, "24h": 0.60}
	c.Fees = map[string]HouseFees{
		"alliance": {Cut: 0.05, Deposit: factionDeposit},
		"horde":    {Cut: 0.05, Deposit: factionDeposit},
		"neutral":  {Cut: 0.15, Deposit: map[string]float64{"2h": 0.25, "8h": 1.00, "24h": 3.00}},
	}
	c.Sales.Window = 72 * time.Hour
	c.Collect.Interval = 30 * time.Minute
	c.Collect.ItemRetryAfter = 72 * time.Hour
	c.Collect.MaxItemLookups = 300
	return c
}

// Load reads path on top of the defaults and applies environment
// overrides. A missing file is fine when optional is true.
func Load(path string, optional bool) (Config, error) {
	c := Default()
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && optional:
	case err != nil:
		return Config{}, fmt.Errorf("read config: %w", err)
	default:
		if err := yaml.Unmarshal(data, &c); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	c.applyEnv(os.Getenv)
	return c, c.Validate()
}

func (c *Config) applyEnv(getenv func(string) string) {
	if v := getenv(EnvClientID); v != "" {
		c.Blizzard.ClientID = v
	}
	if v := getenv(EnvClientSecret); v != "" {
		c.Blizzard.ClientSecret = v
	}
	if v := getenv(EnvFaction); v != "" {
		c.Trading.Faction = v
	}
}

// Validate reports the first invalid setting.
func (c Config) Validate() error {
	if !slices.Contains(regions, c.Region) {
		return fmt.Errorf("config: region %q is not one of %v", c.Region, regions)
	}
	if !slices.Contains(locales, c.Locale) {
		return fmt.Errorf("config: locale %q is not one of %v", c.Locale, locales)
	}
	if _, ok := Rulesets[c.Ruleset]; !ok {
		return fmt.Errorf("config: unknown ruleset %q (valid: pvp, normal, rp, rp-pvp, hardcore)", c.Ruleset)
	}
	if c.Database == "" || c.LogFile == "" {
		return errors.New("config: database and log_file must not be empty")
	}
	if c.Blizzard.RequestsPerSecond <= 0 || c.Blizzard.RequestsPerSecond > 50 {
		return fmt.Errorf("config: blizzard.requests_per_second %v must be above 0 and at most 50", c.Blizzard.RequestsPerSecond)
	}
	if c.Collect.MaxItemLookups < 0 {
		return errors.New("config: collect.max_item_lookups must not be negative")
	}
	for _, f := range market.Factions {
		fees, ok := c.Fees[feeKeys[f]]
		if !ok {
			return fmt.Errorf("config: fees for %s are missing", f)
		}
		if fees.Cut < 0 || fees.Cut >= 1 {
			return fmt.Errorf("config: %s cut %v must be between 0 and 1", f, fees.Cut)
		}
		if _, ok := fees.Deposit[c.Trading.PostDuration]; !ok {
			return fmt.Errorf("config: %s has no deposit rate for post_duration %q", f, c.Trading.PostDuration)
		}
	}
	if c.Trading.Faction != "" {
		if _, err := c.HomeFaction(); err != nil {
			return err
		}
	}
	if c.Sales.Window <= 0 || c.Collect.Interval <= 0 || c.Trading.DemandHorizon <= 0 {
		return errors.New("config: sales.window, collect.interval and trading.demand_horizon must be positive")
	}
	return nil
}

// RequireCredentials reports a helpful error when API credentials are missing.
func (c Config) RequireCredentials() error {
	if c.Blizzard.ClientID == "" || c.Blizzard.ClientSecret == "" {
		return fmt.Errorf("config: Blizzard API credentials missing; create a client at https://develop.battle.net and set %s and %s", EnvClientID, EnvClientSecret)
	}
	return nil
}

// HomeFaction returns the player's faction, which decides which of the two
// faction houses is traded against Blackwater.
func (c Config) HomeFaction() (market.Faction, error) {
	f, err := market.ParseFaction(c.Trading.Faction)
	if err != nil || f == market.Neutral {
		return 0, fmt.Errorf("config: trading.faction must be alliance or horde, got %q", c.Trading.Faction)
	}
	return f, nil
}

// RulesetID returns the API ID of the configured ruleset.
func (c Config) RulesetID() int { return Rulesets[c.Ruleset].ID }

// Houses returns the three auction houses to track.
func (c Config) Houses() []market.House {
	r := Rulesets[c.Ruleset]
	pick := func(override, def int) int {
		if override != 0 {
			return override
		}
		return def
	}
	return []market.House{
		{ID: pick(c.HouseOverrides.Alliance, r.Alliance), Faction: market.Alliance},
		{ID: pick(c.HouseOverrides.Horde, r.Horde), Faction: market.Horde},
		{ID: pick(c.HouseOverrides.Neutral, r.Neutral), Faction: market.Neutral},
	}
}

// RequestInterval is the pause between two API calls.
func (c Config) RequestInterval() time.Duration {
	return time.Duration(float64(time.Second) / c.Blizzard.RequestsPerSecond)
}

// ArbitrageSettings translates the trading and fee sections for the
// player's faction. It fails when no valid faction is set.
func (c Config) ArbitrageSettings() (arbitrage.Settings, error) {
	faction, err := c.HomeFaction()
	if err != nil {
		return arbitrage.Settings{}, err
	}
	s := c.TradingSettings()
	s.Faction = faction
	return s, nil
}

// TradingSettings translates the trading and fee sections without a
// faction, e.g. for picking items worth a name lookup.
func (c Config) TradingSettings() arbitrage.Settings {
	houses := map[market.Faction]arbitrage.HouseFees{}
	for _, f := range market.Factions {
		fees := c.Fees[feeKeys[f]]
		houses[f] = arbitrage.HouseFees{Cut: fees.Cut, DepositRate: fees.Deposit[c.Trading.PostDuration]}
	}
	return arbitrage.Settings{
		Fees:              arbitrage.FeeSchedule{Houses: houses},
		Undercut:          market.Money(c.Trading.Undercut),
		MinProfit:         market.Money(c.Trading.MinProfit),
		DemandHorizonDays: c.Trading.DemandHorizon.Hours() / 24,
	}
}
