// Package cli implements the command line interface: argument parsing,
// command dispatch and terminal output.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/app"
	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/config"
)

// DefaultConfigPath is used when -config is not given. It may be missing.
const DefaultConfigPath = "config.yaml"

// Collector is the collect use case.
type Collector interface {
	Collect(ctx context.Context) (app.CollectReport, error)
}

// OpportunityFinder is the query use case.
type OpportunityFinder interface {
	Top(ctx context.Context, q app.Query) (app.Result, error)
}

// Pinger checks whether the API accepts requests.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Services are the use cases a command needs.
type Services struct {
	Collector     Collector
	Pinger        Pinger
	Opportunities OpportunityFinder
	Logger        *slog.Logger // the log file; API requests are logged there too
	Close         func() error
}

// Factory builds Services from a configuration.
type Factory func(cfg config.Config) (*Services, error)

// CLI runs commands. Its fields are the seams used by tests.
type CLI struct {
	Stdout io.Writer
	Stderr io.Writer
	Build  Factory
	Now    func() time.Time
}

const usage = `WoW Forever auction house arbitrage finder

Usage:
  arbitrage [-config file] <command> [flags]

Commands:
  idle      do nothing until stopped (default in the container, so that
            collecting only starts when you ask for it)
  ping      send one request to check credentials and whether Blizzard
            still rate limits this app (exit code 0 = OK)
  collect   download all three auction houses once and store the snapshot
            -watch          keep collecting every collect.interval
  top       list the best trades between your faction's house and Blackwater
            Export: buy in your house, list in Blackwater below the other
                    faction's price. Import: buy in Blackwater, sell at home.
            -filter REGEX   only items whose name matches (case-insensitive)
            -limit N        number of rows (default 20, 0 = all)
            -sort KEY       daily | total | margin | roi (default daily)
            -type TYPE      export | import (default both)
            -refresh        collect fresh data first
            -json           print JSON instead of a table
            -faction NAME   your faction: alliance | horde (overrides trading.faction)
  help      show this help

Credentials are read from BLIZZARD_CLIENT_ID and BLIZZARD_CLIENT_SECRET.
ARBITRAGE_FACTION (alliance | horde) overrides trading.faction.
`

// Run executes the command line and returns the process exit code.
func (c *CLI) Run(ctx context.Context, args []string) int {
	err := c.run(ctx, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(c.Stdout, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(c.Stderr, "error: %v\n", err)
		if errors.Is(err, errUsage) {
			fmt.Fprint(c.Stderr, "\n"+usage)
			return 2
		}
		return 1
	}
	return 0
}

var errUsage = errors.New("invalid usage")

func (c *CLI) run(ctx context.Context, args []string) error {
	global := flag.NewFlagSet("arbitrage", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	configPath := global.String("config", DefaultConfigPath, "path to the YAML config")
	if err := parseFlags(global, args); err != nil {
		return err
	}
	if global.NArg() == 0 {
		return fmt.Errorf("%w: missing command", errUsage)
	}

	command, rest := global.Arg(0), global.Args()[1:]
	switch command {
	case "help":
		fmt.Fprint(c.Stdout, usage)
		return nil
	case "idle":
		return c.idle(ctx)
	case "collect", "top", "ping":
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, command)
	}

	cfg, err := config.Load(*configPath, *configPath == DefaultConfigPath)
	if err != nil {
		return err
	}
	switch command {
	case "collect":
		return c.collect(ctx, cfg, rest)
	case "ping":
		return c.ping(ctx, cfg, rest)
	}
	return c.top(ctx, cfg, rest)
}

func (s *Services) close() {
	if s.Close != nil {
		s.Close()
	}
}

func (s *Services) log() *slog.Logger {
	if s.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Logger
}

// idle blocks until the context ends. It lets a container stay up without
// sending a single request until a collection is started explicitly.
func (c *CLI) idle(ctx context.Context) error {
	fmt.Fprintln(c.Stdout, "idle: no requests are sent. Start collecting with `arbitrage collect -watch`.")
	<-ctx.Done()
	return nil
}

func (c *CLI) collect(ctx context.Context, cfg config.Config, args []string) error {
	fs := newFlagSet("collect")
	watch := fs.Bool("watch", false, "")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := cfg.RequireCredentials(); err != nil {
		return err
	}
	svc, err := c.Build(cfg)
	if err != nil {
		return err
	}
	defer svc.close()

	svc.log().Info("collect started", "watch", *watch, "interval", cfg.Collect.Interval.String())
	for {
		err := c.collectOnce(ctx, svc)
		if !*watch || app.IsFatal(err) {
			return err
		}
		if err != nil {
			fmt.Fprintf(c.Stderr, "warning: %v\n", err)
		}
		fmt.Fprintf(c.Stdout, "next collection in %s (Ctrl+C to stop)\n\n", cfg.Collect.Interval)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(cfg.Collect.Interval):
		}
	}
}

// ping checks API access with a single request and logs the outcome.
func (c *CLI) ping(ctx context.Context, cfg config.Config, args []string) error {
	if err := parseFlags(newFlagSet("ping"), args); err != nil {
		return err
	}
	if err := cfg.RequireCredentials(); err != nil {
		return err
	}
	svc, err := c.Build(cfg)
	if err != nil {
		return err
	}
	defer svc.close()

	err = svc.Pinger.Ping(ctx)
	switch {
	case err == nil:
		svc.log().Info("ping ok")
		fmt.Fprintln(c.Stdout, "OK: the Blizzard API accepts requests from this app.")
		return nil
	case app.IsFatal(err):
		svc.log().Error("ping: still rate limited", "error", err)
		return fmt.Errorf("still rate limited by Blizzard, wait before collecting: %w", err)
	default:
		svc.log().Error("ping failed", "error", err)
		return fmt.Errorf("ping failed: %w", err)
	}
}

// collectOnce runs one collection and logs it. A fatal error (429 Too Many
// Requests) is logged as the reason for terminating and returned.
func (c *CLI) collectOnce(ctx context.Context, svc *Services) error {
	report, err := svc.Collector.Collect(ctx)
	printReport(c.Stdout, report, c.Now())
	logReport(svc.log(), report, err)
	if app.IsFatal(err) {
		svc.log().Error("terminating: the API rate limit was hit, no further requests are sent", "error", err)
		return fmt.Errorf("terminating: %w", err)
	}
	return err
}

func (c *CLI) top(ctx context.Context, cfg config.Config, args []string) error {
	fs := newFlagSet("top")
	filter := fs.String("filter", "", "")
	limit := fs.Int("limit", 20, "")
	sortBy := fs.String("sort", string(arbitrage.ByDailyProfit), "")
	refresh := fs.Bool("refresh", false, "")
	asJSON := fs.Bool("json", false, "")
	faction := fs.String("faction", "", "")
	kind := fs.String("type", "", "")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	query, err := buildQuery(*filter, *sortBy, *kind, *limit)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if *faction != "" {
		cfg.Trading.Faction = *faction
	}
	if _, err := cfg.HomeFaction(); err != nil {
		return fmt.Errorf("%v; set trading.faction in config.yaml, set %s, or pass -faction alliance|horde", err, config.EnvFaction)
	}
	if *refresh {
		if err := cfg.RequireCredentials(); err != nil {
			return err
		}
	}

	svc, err := c.Build(cfg)
	if err != nil {
		return err
	}
	defer svc.close()

	if *refresh {
		if err := c.collectOnce(ctx, svc); app.IsFatal(err) {
			return err
		} else if err != nil {
			fmt.Fprintf(c.Stderr, "warning: %v\ncontinuing with the data that is available\n", err)
		}
	}

	start := time.Now()
	result, err := svc.Opportunities.Top(ctx, query)
	if err != nil {
		svc.log().Error("top failed", "error", err)
		return err
	}
	svc.log().Info("top", "rows", len(result.Rows), "matched", result.Matched, "duration", time.Since(start).Round(time.Millisecond).String())
	if *asJSON {
		return writeJSON(c.Stdout, result)
	}
	return printOpportunities(c.Stdout, result, query, c.Now())
}

func buildQuery(filter, sortBy, kind string, limit int) (app.Query, error) {
	key, err := arbitrage.ParseSortKey(sortBy)
	if err != nil {
		return app.Query{}, err
	}
	k, err := arbitrage.ParseKind(kind)
	if err != nil {
		return app.Query{}, err
	}
	if limit < 0 {
		return app.Query{}, fmt.Errorf("limit must not be negative")
	}
	q := app.Query{SortBy: key, Kind: k, Limit: limit}
	if filter != "" {
		re, err := regexp.Compile("(?i)" + filter)
		if err != nil {
			return app.Query{}, fmt.Errorf("invalid filter: %v", err)
		}
		q.NameFilter = re
	}
	return q, nil
}

// parseFlags parses args, passing -h through as flag.ErrHelp and marking
// every other failure as a usage error.
func parseFlags(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}
	return fmt.Errorf("%w: %v", errUsage, err)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}
