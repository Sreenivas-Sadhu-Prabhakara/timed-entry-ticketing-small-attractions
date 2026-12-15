package tickets

import "testing"

func TestParseMinor(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"120", 12000},
		{"120.5", 12050},
		{"120.50", 12050},
		{"0.01", 1},
		{"0", 0},
		{".5", 50},
		{"1,20,000.50", 12000050},
		{"₱250", 25000},
		{"₹250", 25000},
		{"Rs. 250", 25000},
		{"PHP 1,250.75", 125075},
		{" 99 ", 9900},
	}
	for _, tc := range cases {
		got, err := ParseMinor(tc.in)
		if err != nil {
			t.Errorf("ParseMinor(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseMinor(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// Three decimal places is refused outright. The alternative — rounding it —
// would mean the tool quietly charging a different amount from the one the
// operator typed, and there is no rounding mode that makes that acceptable at
// a ticket counter.
func TestNoRoundingAnywhere(t *testing.T) {
	for _, bad := range []string{"120.555", "120.", "1.2345", "abc", "12a", "-50", "1234567890123"} {
		if got, err := ParseMinor(bad); err == nil {
			t.Errorf("ParseMinor(%q) = %d, want an error rather than a rounded value", bad, got)
		}
	}
	if _, err := ParseMinor(""); err == nil {
		t.Error("an empty amount should be an error")
	}
	// Above the cap, refused rather than wrapped.
	if _, err := ParseMinor("20000000"); err == nil {
		t.Error("an amount above the cap should be refused")
	}
}

// Every amount this tool produces is a sum of integer products. This pins that
// a party priced in minor units gives an exact total with no drift, which is
// the whole reason the figures are integers: 0.1 + 0.2 in binary floating
// point is not 0.3, and a day of that is a day of wrong takings.
func TestPartyTotalsAreExactIntegers(t *testing.T) {
	lines := []PartyLine{
		{PriceMinor: 3333, Count: 3}, // 99.99 × 3
		{PriceMinor: 1, Count: 7},    // 0.01 × 7
		{PriceMinor: 0, Count: 2},    // free admission
	}
	var total int64
	for _, l := range lines {
		total += l.LineTotalMinor()
	}
	if total != 10006 {
		t.Fatalf("total = %d minor units, want 10006", total)
	}
	if got := Decimal(total); got != "100.06" {
		t.Fatalf("Decimal = %q, want \"100.06\"", got)
	}
}

func TestDecimalAndFormat(t *testing.T) {
	if got := Decimal(0); got != "0.00" {
		t.Errorf("Decimal(0) = %q", got)
	}
	if got := Decimal(5); got != "0.05" {
		t.Errorf("Decimal(5) = %q", got)
	}
	if got := Decimal(-12345); got != "-123.45" {
		t.Errorf("Decimal(-12345) = %q", got)
	}
	if got := Format(12345678, India); got != "₹1,23,456.78" {
		t.Errorf("India format = %q", got)
	}
	if got := Format(12345678, Philippines); got != "₱123,456.78" {
		t.Errorf("PH format = %q", got)
	}
	if got := Format(45000, India); got != "₹450" {
		t.Errorf("whole amount should drop the decimals, got %q", got)
	}
}

func TestParseMarketRejectsAnythingElse(t *testing.T) {
	for _, good := range []string{"IN", "in", " PH ", "ph"} {
		if _, err := ParseMarket(good); err != nil {
			t.Errorf("ParseMarket(%q): %v", good, err)
		}
	}
	// A form that posts its own label text instead of a value must not be
	// believed (trap 12).
	for _, bad := range []string{"", "India", "— choose a market —", "US"} {
		if _, err := ParseMarket(bad); err == nil {
			t.Errorf("ParseMarket(%q) should be refused", bad)
		}
	}
}

func TestCurrencyAndMinorName(t *testing.T) {
	if India.Currency() != "INR" || Philippines.Currency() != "PHP" {
		t.Fatal("wrong currency codes")
	}
	if India.MinorName() != "paise" || Philippines.MinorName() != "centavos" {
		t.Fatal("wrong minor unit names")
	}
}
