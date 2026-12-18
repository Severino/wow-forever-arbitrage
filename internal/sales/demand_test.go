package sales

import (
	"testing"
	"time"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

func TestDemandModel(t *testing.T) {
	alliance := market.House{ID: 111, Faction: market.Alliance}
	horde := market.House{ID: 114, Faction: market.Horde}
	neutral := market.House{ID: 117, Faction: market.Neutral}

	observed := []Observed{
		{House: alliance, Duration: 48 * time.Hour},
		{House: horde, Duration: 12 * time.Hour},
		{House: neutral, Duration: time.Hour}, // too short
	}
	totals := []Total{
		{HouseID: 111, ItemID: 1, Units: 10},
		{HouseID: 114, ItemID: 1, Units: 3},
		{HouseID: 117, ItemID: 1, Units: 99},
		{HouseID: 999, ItemID: 1, Units: 99}, // unknown house
	}
	m := NewDemandModel(totals, observed)

	if v, ok := m.PerDay(market.Alliance, 1); !ok || v != 5 {
		t.Errorf("alliance = %v, %v; want 5/day", v, ok)
	}
	if v, ok := m.PerDay(market.Horde, 1); !ok || v != 6 {
		t.Errorf("horde = %v, %v; want 6/day", v, ok)
	}
	if v, ok := m.PerDay(market.Horde, 2); !ok || v != 0 {
		t.Errorf("unsold item = %v, %v; want 0, known", v, ok)
	}
	if _, ok := m.PerDay(market.Neutral, 1); ok {
		t.Error("neutral was observed too briefly to be known")
	}
	if !m.HasData() {
		t.Error("expected HasData")
	}
	if NewDemandModel(nil, nil).HasData() {
		t.Error("empty model should have no data")
	}
}
