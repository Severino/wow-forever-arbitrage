package market

import (
	"fmt"
	"strings"
	"time"
)

// Faction identifies which of the three auction houses a listing belongs to.
type Faction int

// The three auction houses. Neutral is the Blackwater house, the only
// place where Alliance and Horde trade with each other.
const (
	Alliance Faction = iota
	Horde
	Neutral
)

// Factions lists every faction in display order.
var Factions = []Faction{Alliance, Horde, Neutral}

func (f Faction) String() string {
	switch f {
	case Alliance:
		return "Alliance"
	case Horde:
		return "Horde"
	case Neutral:
		return "Blackwater"
	default:
		return fmt.Sprintf("Faction(%d)", int(f))
	}
}

// Opponent returns the other player faction: Horde for Alliance and vice
// versa. The neutral house has no opponent and returns itself.
func (f Faction) Opponent() Faction {
	switch f {
	case Alliance:
		return Horde
	case Horde:
		return Alliance
	default:
		return f
	}
}

// MarshalText encodes the faction by name, e.g. in JSON output.
func (f Faction) MarshalText() ([]byte, error) {
	return []byte(strings.ToLower(f.String())), nil
}

// ParseFaction accepts "alliance", "horde", "neutral" or "blackwater".
func ParseFaction(s string) (Faction, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "alliance":
		return Alliance, nil
	case "horde":
		return Horde, nil
	case "neutral", "blackwater":
		return Neutral, nil
	}
	return 0, fmt.Errorf("unknown faction %q", s)
}

// House is one auction house as the Blizzard API addresses it.
type House struct {
	ID      int
	Faction Faction
}

// TimeLeft is the coarse remaining-duration bucket the API reports.
type TimeLeft int

// Time-left buckets as defined by the Blizzard API.
const (
	Short    TimeLeft = iota // under 30 minutes
	Medium                   // 30 minutes to 2 hours
	Long                     // 2 to 12 hours
	VeryLong                 // 12 to 48 hours
)

var timeLeftNames = map[string]TimeLeft{
	"SHORT":     Short,
	"MEDIUM":    Medium,
	"LONG":      Long,
	"VERY_LONG": VeryLong,
}

// ParseTimeLeft converts the API string (e.g. "VERY_LONG") to a bucket.
func ParseTimeLeft(s string) (TimeLeft, error) {
	if t, ok := timeLeftNames[strings.ToUpper(s)]; ok {
		return t, nil
	}
	return 0, fmt.Errorf("unknown time_left %q", s)
}

func (t TimeLeft) String() string {
	for name, v := range timeLeftNames {
		if v == t {
			return name
		}
	}
	return fmt.Sprintf("TimeLeft(%d)", int(t))
}

// MinRemaining is the shortest time an auction in this bucket can still run.
// An auction that vanishes sooner than this cannot have expired.
func (t TimeLeft) MinRemaining() time.Duration {
	switch t {
	case Medium:
		return 30 * time.Minute
	case Long:
		return 2 * time.Hour
	case VeryLong:
		return 12 * time.Hour
	default:
		return 0
	}
}

// Listing is a single auction with a buyout price.
type Listing struct {
	AuctionID int64
	ItemID    int
	UnitPrice Money
	Quantity  int
	TimeLeft  TimeLeft
}

// Snapshot is the full content of one auction house at one point in time.
type Snapshot struct {
	House    House
	TakenAt  time.Time
	Listings []Listing
}

// ItemIDs returns the distinct item IDs present in the snapshot.
func (s Snapshot) ItemIDs() []int {
	seen := make(map[int]struct{}, len(s.Listings))
	ids := make([]int, 0, len(s.Listings))
	for _, l := range s.Listings {
		if _, ok := seen[l.ItemID]; !ok {
			seen[l.ItemID] = struct{}{}
			ids = append(ids, l.ItemID)
		}
	}
	return ids
}

// Item is the static information we keep about an item.
type Item struct {
	ID          int
	Name        string
	VendorPrice Money // what a vendor pays; base for the AH deposit
}

// DisplayName returns the item name, or a placeholder when it is unknown.
func (i Item) DisplayName() string {
	if i.Name != "" {
		return i.Name
	}
	return fmt.Sprintf("Item #%d", i.ID)
}

// Sale is an inferred purchase of units of an item in one house.
type Sale struct {
	HouseID    int
	ItemID     int
	Units      int
	ObservedAt time.Time
}
