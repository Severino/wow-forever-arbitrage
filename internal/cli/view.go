package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/app"
	"github.com/Severino/wow-forever-arbitrage/internal/arbitrage"
	"github.com/Severino/wow-forever-arbitrage/internal/market"
	"github.com/Severino/wow-forever-arbitrage/internal/sales"
)

const (
	dash             = "–"
	warningMark      = "⚠ "
	itemColumnWidth  = 34
	staleDataWarning = 3 * time.Hour
)

var opportunityColumns = []Column{
	{Title: "#", Align: Right},
	{Title: "Item", MaxWidth: itemColumnWidth},
	{Title: "Type"},
	{Title: "Units", Align: Right},
	{Title: "Ø Buy", Align: Right},
	{Title: "Sell at", Align: Right},
	{Title: "Blackwater low", Align: Right},
	{Title: "Profit/unit", Align: Right},
	{Title: "ROI", Align: Right},
	{Title: "Sold/day", Align: Right},
	{Title: "Profit/day", Align: Right},
	{Title: "Total profit", Align: Right},
}

var sortLabels = map[arbitrage.SortKey]string{
	arbitrage.ByDailyProfit: "expected profit per day",
	arbitrage.ByTotalProfit: "total profit",
	arbitrage.ByUnitProfit:  "profit per unit",
	arbitrage.ByROI:         "return on investment",
}

func printOpportunities(w io.Writer, r app.Result, q app.Query, now time.Time) error {
	printHouses(w, r.Houses, now)

	if len(r.Rows) == 0 {
		_, err := fmt.Fprintln(w, "No profitable opportunities found.")
		return err
	}

	rows := make([][]string, len(r.Rows))
	for i, row := range r.Rows {
		rows[i] = opportunityCells(i+1, row)
	}
	if err := (Table{Columns: opportunityColumns, Rows: rows}).Render(w); err != nil {
		return err
	}

	fmt.Fprintf(w, "Showing %d of %d opportunities, ranked by %s.\n", len(r.Rows), r.Matched, rankingLabel(q.SortBy, r.HasDemandData))
	printLegend(w, r.Rows)
	if !r.HasDemandData {
		fmt.Fprintf(w, "Sales history is still being collected (at least %s of observation needed); keep `collect -watch` running.\n", sales.MinObserved)
	}
	return nil
}

func opportunityCells(rank int, row app.Row) []string {
	soldPerDay, dailyProfit := dash, dash
	if row.DemandKnown {
		soldPerDay = strconv.FormatFloat(row.SalesPerDay, 'f', 1, 64)
		dailyProfit = row.DailyProfit.String()
	}
	return []string{
		strconv.Itoa(rank),
		row.ItemName,
		kindLabels[row.Kind],
		strconv.Itoa(row.Units),
		row.AvgBuyPrice.String(),
		row.SellPrice.String(),
		blackwaterLow(row),
		row.UnitProfit.String(),
		fmt.Sprintf("%.0f%%", row.ROI*100),
		soldPerDay,
		dailyProfit,
		row.TotalProfit.String(),
	}
}

var kindLabels = map[arbitrage.Kind]string{arbitrage.Export: "Export", arbitrage.Import: "Import"}

// blackwaterLow shows, for exports, the cheapest Blackwater listing you
// compete with, marked when it is already below your listing price.
func blackwaterLow(row app.Row) string {
	if row.Kind != arbitrage.Export || row.SellHouseLow == 0 {
		return dash
	}
	if row.UndercutRisk {
		return warningMark + row.SellHouseLow.String()
	}
	return row.SellHouseLow.String()
}

// printLegend explains the two trade types for the player's faction and
// the warning mark, if any row uses it.
func printLegend(w io.Writer, rows []app.Row) {
	var home market.Faction
	warn := false
	for _, r := range rows {
		home = r.Buy
		if r.Kind == arbitrage.Import {
			home = r.Sell
		}
		warn = warn || r.UndercutRisk
	}
	fmt.Fprintf(w, "Export: buy in %s, list in Blackwater just below the %s price (sells to %s players).\n", home, home.Opponent(), home.Opponent())
	fmt.Fprintf(w, "Import: buy in Blackwater, sell in %s. You do both steps yourself.\n", home)
	if warn {
		fmt.Fprintf(w, "%sBlackwater already lists below your price: undercut it or expect slower sales.\n", warningMark)
	}
}

// rankingLabel explains the effective ranking: daily profit falls back to
// total profit while no sales history exists.
func rankingLabel(key arbitrage.SortKey, hasDemand bool) string {
	if key == arbitrage.ByDailyProfit && !hasDemand {
		return sortLabels[arbitrage.ByTotalProfit]
	}
	return sortLabels[key]
}

func printHouses(w io.Writer, houses []app.HouseStatus, now time.Time) {
	for _, h := range houses {
		age := now.Sub(h.TakenAt)
		note := ""
		if age > staleDataWarning {
			note = "  (stale, run collect)"
		}
		fmt.Fprintf(w, "%-10s house %d: %6d listings, data from %s ago%s\n", h.Faction, h.HouseID, h.Listings, formatAge(age), note)
	}
	fmt.Fprintln(w)
}

func printReport(w io.Writer, r app.CollectReport, now time.Time) {
	fmt.Fprintf(w, "Collection at %s\n", now.Local().Format("2006-01-02 15:04"))
	for _, h := range r.Houses {
		switch {
		case h.Err != nil:
			fmt.Fprintf(w, "  %-10s house %d: failed\n", h.House.Faction, h.House.ID)
		case h.Gap:
			fmt.Fprintf(w, "  %-10s house %d: %d listings, too long since the last snapshot to count sales\n", h.House.Faction, h.House.ID, h.Listings)
		case h.Unchanged:
			fmt.Fprintf(w, "  %-10s house %d: no new data since %s\n", h.House.Faction, h.House.ID, h.TakenAt.Local().Format("15:04"))
		default:
			fmt.Fprintf(w, "  %-10s house %d: %d listings, %d units sold since last snapshot\n", h.House.Faction, h.House.ID, h.Listings, h.UnitsSold)
		}
	}
	if r.ItemsFetched > 0 || r.ItemsPending > 0 {
		fmt.Fprintf(w, "  looked up %d item names, %d left for later runs\n", r.ItemsFetched, r.ItemsPending)
	}
	if r.ItemsErr != nil {
		fmt.Fprintf(w, "  some item lookups failed and will be retried: %v\n", r.ItemsErr)
	}
}

// logReport writes the outcome of a collection to the log file.
func logReport(log *slog.Logger, r app.CollectReport, err error) {
	for _, h := range r.Houses {
		attrs := []any{"faction", h.House.Faction.String(), "house", h.House.ID, "listings", h.Listings,
			"units_sold", h.UnitsSold, "unchanged", h.Unchanged, "gap", h.Gap}
		if h.Err != nil {
			log.Warn("house failed", append(attrs, "error", h.Err)...)
			continue
		}
		log.Info("house collected", attrs...)
	}
	attrs := []any{"items_fetched", r.ItemsFetched, "items_pending", r.ItemsPending}
	if r.ItemsErr != nil {
		attrs = append(attrs, "items_error", r.ItemsErr)
	}
	if err != nil {
		log.Warn("collection finished with errors", append(attrs, "error", err)...)
		return
	}
	log.Info("collection finished", attrs...)
}

func formatAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
