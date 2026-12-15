package tickets

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Money in this tool is always an integer count of minor units — paise in
// India, centavos in the Philippines — and the unit is part of every field
// name that carries one (DueMinor, AmountMinor, PriceMinor). Nothing here does
// currency arithmetic in floating point.
//
// ROUNDING: there is none, anywhere. Every amount in this tool is a sum of
// integer minor units — a tariff price multiplied by a whole number of heads,
// added to other such products. No division, no percentage and no average is
// applied to money, so no rounding mode can arise. ParseMinor refuses an
// amount with more than two decimal places rather than rounding it, because an
// amount is something the operator typed and it should mean what it says.
// TestNoRoundingAnywhere in money_test.go pins that behaviour.
//
// If you later add a percentage discount — a senior citizen or PWD rate, say —
// you will have introduced a rounding decision, and you must state and test it
// here. This tool does not ship one: see params.go.

// Market decides the currency, the phone numbering and the payment rail.
type Market string

const (
	India       Market = "IN"
	Philippines Market = "PH"
)

// ParseMarket accepts IN or PH, and nothing else. Selections arriving from a
// form are validated here rather than trusted (see trap 12 in the brief).
func ParseMarket(s string) (Market, error) {
	switch Market(strings.ToUpper(strings.TrimSpace(s))) {
	case India:
		return India, nil
	case Philippines:
		return Philippines, nil
	}
	return "", fmt.Errorf("%q is not a market: use IN or PH", s)
}

// Symbol is the currency sign for someone reading a screen.
func (m Market) Symbol() string {
	if m == Philippines {
		return "₱"
	}
	return "₹"
}

// Currency is the ISO 4217 code, written into the payment link and into the
// signed ticket so a ticket can never be read against the wrong currency.
func (m Market) Currency() string {
	if m == Philippines {
		return "PHP"
	}
	return "INR"
}

// MinorName is what one hundredth of the unit is called, shown in the
// interface beside every amount.
func (m Market) MinorName() string {
	if m == Philippines {
		return "centavos"
	}
	return "paise"
}

// MaxAmountMinor caps a single ticket at 10,000,000.00 so every sum stays far
// inside int64 even after a long day. No small attraction sells a ticket that
// size; the cap exists so a mistyped price cannot overflow a total.
const MaxAmountMinor int64 = 1_000_000_000

// ParseMinor reads an amount typed as "120", "120.5", "1,20,000.50" or "₱250"
// into minor units, exactly. More than two decimal places is refused rather
// than rounded.
func ParseMinor(s string) (int64, error) {
	raw := strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	for _, sym := range []string{"₹", "₱", "Rs.", "Rs", "PHP", "INR"} {
		raw = strings.TrimSpace(strings.TrimPrefix(raw, sym))
	}
	if raw == "" {
		return 0, errors.New("an amount is required")
	}
	if strings.HasPrefix(raw, "-") {
		return 0, fmt.Errorf("%q is negative: a price or an amount received is never below zero", s)
	}
	whole, frac, hasDot := strings.Cut(raw, ".")
	if whole == "" {
		whole = "0"
	}
	if hasDot && (len(frac) == 0 || len(frac) > 2) {
		return 0, fmt.Errorf("%q: use at most two decimal places — this tool rounds nothing", s)
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("%q is not an amount", s)
			}
		}
	}
	if len(whole) > 12 {
		return 0, fmt.Errorf("%q is too large", s)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not an amount", s)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	minor := w*100 + f
	if minor > MaxAmountMinor {
		return 0, fmt.Errorf("%q is above the %s this tool will hold in one amount", s, Decimal(MaxAmountMinor))
	}
	return minor, nil
}

// Decimal renders minor units as a plain two-place decimal, "245.00": the form
// a UPI link's am parameter and a QR Ph amount field carry.
func Decimal(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s%d.%02d", sign, minor/100, minor%100)
}

// Format renders minor units for people: Indian digit grouping (₹1,23,456) for
// India, Western grouping (₱123,456) for the Philippines. A whole amount drops
// the ".00", because that is how the money is spoken at a ticket counter.
func Format(minor int64, m Market) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	whole := strconv.FormatInt(minor/100, 10)
	if m == India {
		whole = groupIndian(whole)
	} else {
		whole = groupThousands(whole)
	}
	if minor%100 == 0 {
		return sign + m.Symbol() + whole
	}
	return fmt.Sprintf("%s%s%s.%02d", sign, m.Symbol(), whole, minor%100)
}

func groupThousands(s string) string {
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func groupIndian(s string) string {
	if len(s) <= 3 {
		return s
	}
	head, tail := s[:len(s)-3], s[len(s)-3:]
	for i := len(head) - 2; i > 0; i -= 2 {
		head = head[:i] + "," + head[i:]
	}
	return head + "," + tail
}
