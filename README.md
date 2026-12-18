# WoW Forever auction house arbitrage

Finds items that are cheap in your faction's WoW Forever auction house and
sell for more in the neutral Blackwater house, or the other way round,
after the house cut. Opportunities are ranked by **expected profit per day**, so
items that actually sell beat items with a large margin that nobody buys.
(The numbers below are illustrative.)

```
Alliance house 111:  14231 listings, data from 12m ago
Horde    house 114:  12877 listings, data from 12m ago
Neutral  house 117:   3120 listings, data from 12m ago

┌───┬─────────────────┬────────────────────┬───────┬─────────────┬─────────────┬─────────────┬─────┬──────────┬─────────────┬──────────────┐
│ # │ Item            │ Route              │ Units │       Ø Buy │     Sell at │ Profit/unit │ ROI │ Sold/day │  Profit/day │ Total profit │
├───┼─────────────────┼────────────────────┼───────┼─────────────┼─────────────┼─────────────┼─────┼──────────┼─────────────┼──────────────┤
│ 1 │ Schwarzer Lotus │ Neutral → Alliance │     4 │ 52g 10s 00c │ 79g 99s 99c │ 15g 89s 90c │ 31% │      3.2 │ 50g 87s 68c │  63g 59s 60c │
│ 2 │ Runenstoff      │ Alliance → Neutral │   120 │     38s 00c │     59s 99c │     12s 99c │ 34% │    310.5 │ 15g 58s 80c │  15g 58s 80c │
└───┴─────────────────┴────────────────────┴───────┴─────────────┴─────────────┴─────────────┴─────┴──────────┴─────────────┴──────────────┘
Showing 2 of 87 opportunities, ranked by expected profit per day.
```

## Setup

1. Install Go 1.26 or newer.
2. Create a free API client at <https://develop.battle.net> and export its
   credentials:
   ```sh
   export BLIZZARD_CLIENT_ID=...
   export BLIZZARD_CLIENT_SECRET=...
   ```
3. Tell the tool your faction: `export ARBITRAGE_FACTION=alliance` (or
   `horde`), `trading.faction` in `config.yaml`, or `top -faction horde`.
4. Optional: `cp config.example.yaml config.yaml` and adjust region,
   ruleset, language or fees. Without a config file the defaults are used:
   EU, ruleset *Normal*, German item names.
5. Build: `make build` (or `go build -o bin/arbitrage ./cmd/arbitrage`).

## Running in Docker

The image is about 20 MB (static binary on distroless, runs as non-root).
The database and an optional `config.yaml` live in the `/data` volume.

```sh
export BLIZZARD_CLIENT_ID=... BLIZZARD_CLIENT_SECRET=... ARBITRAGE_FACTION=alliance
docker compose up -d                                   # collects every 30 min in the background
docker compose run --rm arbitrage top                  # show the table
docker compose run --rm arbitrage top -filter 'stoff$' # any command and flags work
docker compose logs -f                                 # watch the collector
```

To change settings, copy `config.example.yaml` into the volume as
`config.yaml`, e.g.
`docker compose cp config.yaml arbitrage:/data/config.yaml`, then
`docker compose restart`.

Without compose:

```sh
docker build -t wow-forever-arbitrage .
docker run -d --name arbitrage -v arbitrage-data:/data \
  -e BLIZZARD_CLIENT_ID -e BLIZZARD_CLIENT_SECRET -e ARBITRAGE_FACTION wow-forever-arbitrage
docker exec -it arbitrage arbitrage top
```

## Usage

```sh
bin/arbitrage collect -watch          # keep this running: snapshots every 30 min
bin/arbitrage top                     # top 20 opportunities
bin/arbitrage top -filter 'stoff$'    # only items whose name matches (regex, case-insensitive)
bin/arbitrage top -sort roi -limit 50 # other rankings: daily, total, margin, roi
bin/arbitrage top -refresh            # collect once, then list
bin/arbitrage top -json               # machine-readable output
```

The sales estimate needs history: for the first few hours the ranking
falls back to total profit, and the table says so. After a day or two of
`collect -watch` the daily numbers become meaningful.

## How it works

1. **Collect.** Each auction house is one API request (plus one for
   commodities) that returns every listing. The tool keeps only the latest
   snapshot per house, so the database stays small.
2. **Infer sales.** The API has no sales history. Comparing a snapshot with
   the previous one, an auction that vanished although its time-left bucket
   guarantees it could not have expired yet counts as sold; a shrinking
   quantity counts the difference. Cancelled auctions look like sales and
   auctions listed and bought between two snapshots are missed, so treat the
   numbers as estimates. Sales per day are divided by the time the tool was
   actually watching: if snapshots are more than 3 hours apart (laptop
   asleep, collector stopped), that period counts neither as sales nor as
   observed time.
3. **Find routes.** A character can only reach its own faction's house and
   Blackwater, so there are exactly two routes: your faction → Blackwater and
   Blackwater → your faction. For each item the tool walks the cheapest
   listings in the buy house while buying is still profitable against the
   cheapest listing in the sell house minus an undercut, after the sell
   house's cut (5 % faction, 15 % Blackwater). The number of units is capped
   by what the sell house is expected to absorb. All three houses are still
   collected, so switching faction needs no new history.
4. **Rank** by expected profit per day = profit per unit × min(units, sales per day).

Deposits are refunded when an item sells, so they are not subtracted from
profit; the JSON output shows them per unit as capital at risk.

## Architecture

```
cmd/arbitrage        main: signal handling, starts the CLI
internal/cli         flags, commands, table rendering, wiring of concrete types
internal/app         use cases: Collector, OpportunityService (UI independent)
internal/arbitrage   fees, order books, opportunity finder, ranking
internal/sales       sale detection between snapshots, demand model
internal/catalog     item names and vendor prices with a persistent cache
internal/blizzard    Battle.net OAuth + Game Data API client
internal/storage     SQLite repository (pure Go driver, no cgo)
internal/config      YAML config, defaults, validation
internal/market      domain types: Money, Faction, House, Listing, Snapshot
```

Dependencies point inward: `app` defines the small interfaces it needs and
`cli/wire.go` is the only place that knows every concrete type. That keeps
each package testable in isolation (`go test ./...`, including an
end-to-end test against a fake Battle.net server).

### Planned web API

`app.OpportunityService.Top` already returns JSON-ready results (see
`top -json`). A future `serve` command only needs an HTTP handler that maps
query parameters to `app.Query`, plus a middleware that checks an API key
header; the collector keeps running as it does now. No business logic
has to move.

## Caveats

- WoW Forever's API is not officially documented yet. The ruleset and house
  IDs in `internal/config` come from community findings and can be
  overridden in the config file.
- The item endpoint does not know many Forever items yet. Those appear as
  `Item #12345` (the filter matches that text too) and are looked up again
  every `collect.item_retry_after`.
- Random-suffix items ("… of the Eagle") are grouped by base item ID.
- Using the official API is within Blizzard's API terms. Trading by hand on
  the results is normal gameplay; automating the game client is not.
