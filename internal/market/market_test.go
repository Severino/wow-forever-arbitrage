package market

import (
	"testing"
	"time"
)

func TestMoneyString(t *testing.T) {
	tests := []struct {
		in   Money
		want string
	}{
		{0, "0c"},
		{7, "7c"},
		{503, "5s 03c"},
		{120503, "12g 05s 03c"},
		{-120503, "-12g 05s 03c"},
		{-42, "-42c"},
	}
	for _, tt := range tests {
		if got := tt.in.String(); got != tt.want {
			t.Errorf("Money(%d).String() = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMoneyMul(t *testing.T) {
	if got := Money(100).Mul(0.95); got != 95 {
		t.Errorf("100 * 0.95 = %d", got)
	}
	if got := Money(3).Mul(0.5); got != 2 {
		t.Errorf("3 * 0.5 = %d, want rounding to 2", got)
	}
	if got := Money(-3).Mul(0.5); got != -2 {
		t.Errorf("-3 * 0.5 = %d, want -2", got)
	}
}

func TestParseMoney(t *testing.T) {
	tests := []struct {
		in   string
		want Money
	}{
		{"12345", 12345},
		{"1g", Gold},
		{"1g 50s", Gold + 50*Silver},
		{"1g50s20c", Gold + 50*Silver + 20},
		{"75s", 75 * Silver},
		{" 10C ", 10},
	}
	for _, tt := range tests {
		got, err := ParseMoney(tt.in)
		if err != nil {
			t.Errorf("ParseMoney(%q) error: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseMoney(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
	for _, bad := range []string{"", "abc", "1x", "g"} {
		if _, err := ParseMoney(bad); err == nil {
			t.Errorf("ParseMoney(%q) expected error", bad)
		}
	}
}

func TestParseFaction(t *testing.T) {
	for in, want := range map[string]Faction{"Alliance": Alliance, "horde": Horde, "neutral": Neutral, "Blackwater": Neutral} {
		got, err := ParseFaction(in)
		if err != nil || got != want {
			t.Errorf("ParseFaction(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseFaction("scourge"); err == nil {
		t.Error("expected error for unknown faction")
	}
	if Neutral.String() != "Blackwater" || Faction(9).String() != "Faction(9)" {
		t.Error("unexpected faction string")
	}
	if Alliance.Opponent() != Horde || Horde.Opponent() != Alliance || Neutral.Opponent() != Neutral {
		t.Error("unexpected opponent")
	}
	if b, _ := Neutral.MarshalText(); string(b) != "blackwater" {
		t.Errorf("MarshalText = %s", b)
	}
}

func TestTimeLeft(t *testing.T) {
	tl, err := ParseTimeLeft("very_long")
	if err != nil || tl != VeryLong {
		t.Fatalf("ParseTimeLeft = %v, %v", tl, err)
	}
	if tl.String() != "VERY_LONG" {
		t.Errorf("String() = %q", tl.String())
	}
	if _, err := ParseTimeLeft("FOREVER"); err == nil {
		t.Error("expected error")
	}
	if Short.MinRemaining() != 0 || Medium.MinRemaining() != 30*time.Minute ||
		Long.MinRemaining() != 2*time.Hour || VeryLong.MinRemaining() != 12*time.Hour {
		t.Error("unexpected MinRemaining values")
	}
}

func TestSnapshotItemIDs(t *testing.T) {
	s := Snapshot{Listings: []Listing{{ItemID: 3}, {ItemID: 1}, {ItemID: 3}}}
	ids := s.ItemIDs()
	if len(ids) != 2 || ids[0] != 3 || ids[1] != 1 {
		t.Errorf("ItemIDs() = %v", ids)
	}
}

func TestItemDisplayName(t *testing.T) {
	if (Item{ID: 5, Name: "Leinenstoff"}).DisplayName() != "Leinenstoff" {
		t.Error("expected name")
	}
	if (Item{ID: 5}).DisplayName() != "Item #5" {
		t.Error("expected placeholder")
	}
}
