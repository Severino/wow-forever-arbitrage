// Package market holds the domain types shared by every other package:
// money, factions, auction houses, listings and snapshots.
package market

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Money is an amount in copper, the smallest WoW currency unit.
type Money int64

// Currency units expressed in copper.
const (
	Copper Money = 1
	Silver       = 100 * Copper
	Gold         = 100 * Silver
)

// Gold returns the whole gold part of the amount.
func (m Money) Gold() int64 { return int64(abs(m) / Gold) }

// Silver returns the silver part (0-99) of the amount.
func (m Money) Silver() int64 { return int64(abs(m) % Gold / Silver) }

// Copper returns the copper part (0-99) of the amount.
func (m Money) Copper() int64 { return int64(abs(m) % Silver) }

// String formats the amount the way the game does, e.g. "12g 05s 03c".
// Leading zero units are omitted: 5s 03c, 7c.
func (m Money) String() string {
	sign := ""
	if m < 0 {
		sign = "-"
	}
	switch {
	case abs(m) >= Gold:
		return fmt.Sprintf("%s%dg %02ds %02dc", sign, m.Gold(), m.Silver(), m.Copper())
	case abs(m) >= Silver:
		return fmt.Sprintf("%s%ds %02dc", sign, m.Silver(), m.Copper())
	default:
		return fmt.Sprintf("%s%dc", sign, m.Copper())
	}
}

// Mul multiplies the amount by a factor and rounds to the nearest copper.
func (m Money) Mul(f float64) Money {
	v := float64(m) * f
	if v < 0 {
		return Money(v - 0.5)
	}
	return Money(v + 0.5)
}

var moneyPattern = regexp.MustCompile(`^\s*(?:(\d+)\s*g)?\s*(?:(\d+)\s*s)?\s*(?:(\d+)\s*c)?\s*$`)

// ParseMoney parses amounts like "1g 50s", "75s", "10c" or a plain copper
// number such as "12345".
func ParseMoney(s string) (Money, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, fmt.Errorf("parse money: empty value")
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return Money(n), nil
	}
	parts := moneyPattern.FindStringSubmatch(s)
	if parts == nil || parts[1]+parts[2]+parts[3] == "" {
		return 0, fmt.Errorf("parse money %q: want a format like \"1g 50s 20c\"", s)
	}
	var total Money
	for i, unit := range []Money{Gold, Silver, Copper} {
		if parts[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(parts[i+1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse money %q: %w", s, err)
		}
		total += Money(n) * unit
	}
	return total, nil
}

func abs(m Money) Money {
	if m < 0 {
		return -m
	}
	return m
}
