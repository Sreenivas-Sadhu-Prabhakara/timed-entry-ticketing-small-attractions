package tickets

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A timed-entry ticket is about a wall clock at one place, so this tool keeps
// a slot's day and time as a plain local date and a plain local time of day,
// not as an instant. There is no timezone anywhere in the data file: the
// attraction's clock is the clock on the wall, and a ticket for the 10:00 slot
// on the 20th is for 10:00 on the 20th however the machine is configured.
//
// Instants do appear, but only in one place and clearly labelled: the
// RecordedAt field of a ledger entry, which is the machine's own clock at the
// moment the row was written. The brief requires recording time and a
// user-asserted event time to be separate fields, and here they are: a
// payment's OccurredOn / OccurredAt are the operator's assertion of when the
// money arrived, RecordedAt is when the tool was told.

// Date is a local calendar date. Zero means "not set", which is always an
// error for a slot and never silently treated as today.
type Date struct {
	Year  int        `json:"year"`
	Month time.Month `json:"month"`
	Day   int        `json:"day"`
}

// NewDate builds a date, normalising the way time.Date does.
func NewDate(y int, m time.Month, d int) Date {
	t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return Date{Year: t.Year(), Month: t.Month(), Day: t.Day()}
}

// Today is the machine's current local date.
func Today() Date {
	now := time.Now()
	return Date{Year: now.Year(), Month: now.Month(), Day: now.Day()}
}

// Zero reports whether the date was never set.
func (d Date) Zero() bool { return d.Year == 0 && d.Day == 0 }

func (d Date) String() string {
	if d.Zero() {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}

// ParseDate reads an ISO date. An empty string is the zero date, not an error,
// so an absent query parameter can be told apart from a malformed one.
func ParseDate(s string) (Date, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Date{}, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return Date{}, fmt.Errorf("%q is not a date in the form 2026-01-31", s)
	}
	return Date{Year: t.Year(), Month: t.Month(), Day: t.Day()}, nil
}

// MarshalJSON writes a date as "2026-01-31", so the data file reads like a
// human wrote it.
func (d Date) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON reads the same form.
func (d *Date) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	parsed, err := ParseDate(s)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// Before reports whether d falls earlier in the calendar than other.
func (d Date) Before(other Date) bool { return d.Compare(other) < 0 }

// Compare orders two dates: negative if d is earlier, zero if the same.
func (d Date) Compare(other Date) int {
	if d.Year != other.Year {
		return d.Year - other.Year
	}
	if d.Month != other.Month {
		return int(d.Month) - int(other.Month)
	}
	return d.Day - other.Day
}

// Clock is a local time of day held as minutes from midnight. A slot's start
// and end are both Clocks on the slot's own Date.
type Clock int

// ParseClock reads "09:30" or "9:30". An empty string is -1, which is "not
// set" and is always rejected where a slot needs a time.
func ParseClock(s string) (Clock, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return -1, nil
	}
	hh, mm, ok := strings.Cut(s, ":")
	if !ok {
		return -1, fmt.Errorf("%q is not a time in the form 09:30", s)
	}
	h, errH := strconv.Atoi(strings.TrimSpace(hh))
	m, errM := strconv.Atoi(strings.TrimSpace(mm))
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return -1, fmt.Errorf("%q is not a time between 00:00 and 23:59", s)
	}
	return Clock(h*60 + m), nil
}

// Set reports whether a time of day was given.
func (c Clock) Set() bool { return c >= 0 && c <= 24*60 }

func (c Clock) String() string {
	if !c.Set() {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", int(c)/60, int(c)%60)
}

// MarshalJSON writes a time of day as "09:30".
func (c Clock) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }

// UnmarshalJSON reads the same form.
func (c *Clock) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	parsed, err := ParseClock(s)
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// Stamp is the machine clock at this instant, in RFC 3339 with the machine's
// own offset, used for the RecordedAt of a ledger entry and for nothing else.
func Stamp() string { return time.Now().Format(time.RFC3339) }

// NowClock is the machine's current local time of day, the default the gate
// screen scans against.
func NowClock() Clock {
	now := time.Now()
	return Clock(now.Hour()*60 + now.Minute())
}
