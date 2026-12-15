package tickets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The ledger is the whole of this tool's memory, and it is append-only.
//
// There is no edit path and no delete path anywhere in this package or in the
// HTTP API above it. A mistake is corrected by appending a NEW entry that
// names the one it supersedes — a refund reverses a confirmed payment, a void
// cancels a ticket — and both the original and the correction stay visible.
// Nothing is ever back-dated: an entry's RecordedAt is the machine clock at
// the moment it was appended, and where the operator is asserting when
// something actually happened (the day the money landed in their account, say)
// that assertion goes in OccurredOn, a separate and separately-labelled field.
//
// Every total this tool shows — places taken in a slot, money confirmed for a
// day, what a visitor still owes — is DERIVED by replaying the entries. There
// is no stored running total anywhere, so there is nothing that can drift away
// from the entries it was supposed to summarise.
//
// Each entry also carries the SHA-256 of the entry before it, so the entries
// form a chain. VerifyChain re-walks it and names the index where it breaks.
// That makes the file tamper-EVIDENT, which is a narrow claim and the only one
// made here: see the note on VerifyChain for exactly what it does and does not
// establish.

// EntryKind names what an entry records. Every kind is append-only; the ones
// that correct something carry Supersedes.
type EntryKind string

const (
	// KindSlotOpened puts a timed-entry slot on the register with its places.
	KindSlotOpened EntryKind = "slot-opened"
	// KindSlotRevised changes a slot's capacity or note; it supersedes the
	// entry that last defined the slot and does not erase it.
	KindSlotRevised EntryKind = "slot-revised"
	// KindSlotClosed stops a slot taking new tickets. Tickets already issued
	// against it stay valid at the gate.
	KindSlotClosed EntryKind = "slot-closed"

	// KindTicketIssued issues a ticket and is the moment its places are
	// taken out of the slot — before any money has moved.
	KindTicketIssued EntryKind = "ticket-issued"
	// KindPaymentRequested records that a payment link or code was produced
	// and shown to the visitor. It is NOT a payment.
	KindPaymentRequested EntryKind = "payment-requested"
	// KindPaymentConfirmed is an operator saying, in their own person, that
	// the money arrived. Only this entry makes a ticket admissible.
	KindPaymentConfirmed EntryKind = "payment-confirmed"
	// KindPaymentReversed is a refund: a new entry reversing a confirmed
	// payment, never an edit to it.
	KindPaymentReversed EntryKind = "payment-reversed"
	// KindTicketVoided cancels a ticket and returns its places to the slot.
	KindTicketVoided EntryKind = "ticket-voided"

	// KindAdmitted spends a ticket at the gate. A ticket can carry at most
	// one of these.
	KindAdmitted EntryKind = "admitted"
	// KindAdmissionRefused records a scan that was turned away, with the
	// named reason. Refusals are recorded as loudly as admissions.
	KindAdmissionRefused EntryKind = "admission-refused"
)

// PartyLine is one named rate and how many heads were sold at it.
type PartyLine struct {
	TariffCode string `json:"tariffCode"`
	Label      string `json:"label"`
	PriceMinor int64  `json:"priceMinor"`
	Count      int    `json:"count"`
}

// LineTotalMinor is price × heads, an exact integer product.
func (p PartyLine) LineTotalMinor() int64 { return p.PriceMinor * int64(p.Count) }

// Entry is one row of the append-only ledger. Most fields are empty for most
// kinds; they are all in one struct because the chain hashes one canonical
// rendering and a single shape keeps that rendering in one place.
type Entry struct {
	Seq        int       `json:"seq"`
	Version    string    `json:"version"`
	Kind       EntryKind `json:"kind"`
	RecordedAt string    `json:"recordedAt"`
	Supersedes int       `json:"supersedes,omitempty"`
	Note       string    `json:"note,omitempty"`

	// the slot
	SlotID   string `json:"slotId,omitempty"`
	Date     Date   `json:"date"`
	Start    Clock  `json:"start"`
	End      Clock  `json:"end"`
	Capacity int    `json:"capacity,omitempty"`

	// the ticket
	TicketID string      `json:"ticketId,omitempty"`
	Holder   string      `json:"holder,omitempty"`
	Party    []PartyLine `json:"party,omitempty"`
	Places   int         `json:"places,omitempty"`

	// the money
	AmountMinor int64  `json:"amountMinor,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Method      string `json:"method,omitempty"`
	Reference   string `json:"reference,omitempty"`
	ConfirmedBy string `json:"confirmedBy,omitempty"`

	// the operator's own assertion of the day it happened, kept apart from
	// RecordedAt above, which is the machine clock when the row was written
	OccurredOn Date `json:"occurredOn"`

	// the gate
	Outcome string `json:"outcome,omitempty"`
	ScanAt  Clock  `json:"scanAt"`

	PrevHash string `json:"prevHash"`
	Hash     string `json:"hash"`
}

// newEntry starts an entry of the given kind with every unset time of day at
// -1 rather than at midnight, so an entry that has nothing to do with a clock
// does not read as though it happened at 00:00.
func newEntry(kind EntryKind) Entry {
	return Entry{
		Version:    EntryCanonicalVersion,
		Kind:       kind,
		RecordedAt: Stamp(),
		Start:      -1,
		End:        -1,
		ScanAt:     -1,
	}
}

// Canonical renders the entry as the exact bytes its hash is taken over.
//
// Every field is written as name, byte length and value, so no value can be
// made to look like a field boundary: a note reading "x;places=2:9" encodes as
// one 12-byte value and cannot be read as anything else. Without the length
// prefix, a canonical form built by joining fields is forgeable by typing
// separators into a text field.
//
// The version tag is the first line and the rendering is chosen by the entry's
// OWN version, so a field added to this struct in a later version does not make
// every entry already written verify as broken. An entry whose version this
// build does not know is an error, never a silently-skipped row.
func (e Entry) Canonical() ([]byte, error) {
	switch e.Version {
	case EntryCanonicalVersion:
		return e.canonicalV1(), nil
	case "":
		return nil, fmt.Errorf("entry %d carries no version tag, so there is no way to know which bytes were hashed", e.Seq)
	default:
		return nil, fmt.Errorf("entry %d was written under canonical form %q, which this build of the tool does not know how to re-hash", e.Seq, e.Version)
	}
}

func (e Entry) canonicalV1() []byte {
	var b strings.Builder
	b.WriteString(EntryCanonicalVersion)
	b.WriteByte('\n')

	field := func(name, value string) {
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(len(value)))
		b.WriteByte(':')
		b.WriteString(value)
		b.WriteString(";\n")
	}
	num := func(name string, value int64) { field(name, strconv.FormatInt(value, 10)) }

	field("prevHash", e.PrevHash)
	num("seq", int64(e.Seq))
	field("kind", string(e.Kind))
	field("recordedAt", e.RecordedAt)
	num("supersedes", int64(e.Supersedes))
	field("note", e.Note)
	field("slotId", e.SlotID)
	field("date", e.Date.String())
	field("start", e.Start.String())
	field("end", e.End.String())
	num("capacity", int64(e.Capacity))
	field("ticketId", e.TicketID)
	field("holder", e.Holder)
	num("party", int64(len(e.Party)))
	for i, line := range e.Party {
		prefix := "party" + strconv.Itoa(i) + "."
		field(prefix+"code", line.TariffCode)
		field(prefix+"label", line.Label)
		num(prefix+"priceMinor", line.PriceMinor)
		num(prefix+"count", int64(line.Count))
	}
	num("places", int64(e.Places))
	num("amountMinor", e.AmountMinor)
	field("currency", e.Currency)
	field("method", e.Method)
	field("reference", e.Reference)
	field("confirmedBy", e.ConfirmedBy)
	field("occurredOn", e.OccurredOn.String())
	field("outcome", e.Outcome)
	field("scanAt", e.ScanAt.String())
	return []byte(b.String())
}

// computeHash is the SHA-256 of the canonical form, hex-encoded.
func (e Entry) computeHash() (string, error) {
	raw, err := e.Canonical()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ChainResult is the verdict on re-walking the chain.
type ChainResult struct {
	OK      bool `json:"ok"`
	Entries int  `json:"entries"`
	// BreakSeq is the seq of the first entry whose hash does not match, or
	// whose prevHash does not match the entry before it. Zero when OK.
	BreakSeq int `json:"breakSeq"`
	// BreakIndex is the position in the file of that entry, counted from 0.
	BreakIndex int    `json:"breakIndex"`
	Detail     string `json:"detail"`
}

// VerifyChain re-walks the ledger and names where it breaks.
//
// WHAT THIS PROVES. The entries in this file have not been altered, reordered,
// removed from the middle or inserted into the middle since they were written
// by this tool — because changing any one of them changes its hash, and every
// later entry commits to it.
//
// WHAT IT DOES NOT PROVE. The chain is not a signature: anyone holding the
// file can delete entries from the END and re-walk cleanly, or rewrite the
// whole file from scratch and compute a consistent chain. It says nothing
// about whether a confirmed payment really arrived — only an operator looking
// at their own bank or wallet can say that — and nothing about whether what
// was typed in was true. It detects an edit, in the middle, by someone who did
// not re-compute the chain. That is a real and common case, and it is all this
// is for.
func VerifyChain(entries []Entry) ChainResult {
	out := ChainResult{OK: true, Entries: len(entries)}
	prev := ""
	for i, e := range entries {
		if e.Seq != i+1 {
			out.OK, out.BreakSeq, out.BreakIndex = false, e.Seq, i
			out.Detail = fmt.Sprintf("entry at position %d is numbered %d; the ledger is numbered from 1 with no gaps, so an entry has been removed, inserted or renumbered", i, e.Seq)
			return out
		}
		if e.PrevHash != prev {
			out.OK, out.BreakSeq, out.BreakIndex = false, e.Seq, i
			out.Detail = fmt.Sprintf("entry %d records the previous hash as %s but the entry before it hashes to %s, so the chain was broken at or before this row", e.Seq, short(e.PrevHash), short(prev))
			return out
		}
		want, err := e.computeHash()
		if err != nil {
			out.OK, out.BreakSeq, out.BreakIndex = false, e.Seq, i
			out.Detail = err.Error()
			return out
		}
		if e.Hash != want {
			out.OK, out.BreakSeq, out.BreakIndex = false, e.Seq, i
			out.Detail = fmt.Sprintf("entry %d (%s) stores the hash %s but its contents hash to %s, so this row was altered after it was written", e.Seq, e.Kind, short(e.Hash), short(want))
			return out
		}
		prev = e.Hash
	}
	out.Detail = fmt.Sprintf("all %d entries re-hash to the values stored with them and each one commits to the one before it", len(entries))
	return out
}

func short(hash string) string {
	if hash == "" {
		return "(nothing — the start of the ledger)"
	}
	if len(hash) <= 12 {
		return hash
	}
	return hash[:12] + "…"
}

// ---------- derived state ----------

// TicketStatus is the one word the counter and the gate read. It is always
// derived, never stored.
type TicketStatus string

const (
	// StatusAwaitingPayment — a ticket exists and is holding places, but no
	// operator has confirmed that the money arrived. It will be refused at
	// the gate.
	StatusAwaitingPayment TicketStatus = "awaiting-payment"
	// StatusAdmissible — payment confirmed (or nothing was due), not yet
	// scanned.
	StatusAdmissible TicketStatus = "admissible"
	// StatusAdmitted — scanned at the gate. Spent; a second scan is refused.
	StatusAdmitted TicketStatus = "admitted"
	// StatusVoided — cancelled. Places returned to the slot.
	StatusVoided TicketStatus = "voided"
)

// TicketState is a ticket as the ledger leaves it. Every money figure on it is
// a sum over entries.
type TicketState struct {
	ID       string      `json:"id"`
	SlotID   string      `json:"slotId"`
	Holder   string      `json:"holder"`
	Party    []PartyLine `json:"party"`
	Places   int         `json:"places"`
	Currency string      `json:"currency"`

	DueMinor       int64 `json:"dueMinor"`
	RequestedMinor int64 `json:"requestedMinor"`
	ConfirmedMinor int64 `json:"confirmedMinor"`
	ReversedMinor  int64 `json:"reversedMinor"`
	Confirmations  int   `json:"confirmations"`
	Reversals      int   `json:"reversals"`

	IssuedSeq  int    `json:"issuedSeq"`
	IssuedAt   string `json:"issuedAt"`
	Requested  bool   `json:"paymentRequested"`
	Method     string `json:"method"`
	Voided     bool   `json:"voided"`
	VoidReason string `json:"voidReason"`

	Admitted      bool   `json:"admitted"`
	AdmittedAt    string `json:"admittedAt"`
	AdmittedClock Clock  `json:"admittedClock"`
	RefusedScans  int    `json:"refusedScans"`
}

// NetConfirmedMinor is what the operator has said arrived, less what has been
// reversed. This is the only "paid" figure in the tool and it is a sum.
func (t *TicketState) NetConfirmedMinor() int64 { return t.ConfirmedMinor - t.ReversedMinor }

// OutstandingMinor is what is still owed. Negative means over-collected, which
// is shown rather than clamped: the operator needs to see it.
func (t *TicketState) OutstandingMinor() int64 { return t.DueMinor - t.NetConfirmedMinor() }

// PaymentConfirmed reports whether an operator has confirmed enough money to
// cover the ticket. A ticket with nothing to pay is covered trivially, and
// FreeAdmission below is how the interface tells the two apart so a free
// ticket is never described as "paid".
func (t *TicketState) PaymentConfirmed() bool { return t.NetConfirmedMinor() >= t.DueMinor }

// FreeAdmission reports a ticket with no money due at all.
func (t *TicketState) FreeAdmission() bool { return t.DueMinor == 0 }

// Status derives the one word.
func (t *TicketState) Status() TicketStatus {
	switch {
	case t.Voided:
		return StatusVoided
	case t.Admitted:
		return StatusAdmitted
	case t.PaymentConfirmed():
		return StatusAdmissible
	default:
		return StatusAwaitingPayment
	}
}

// SlotState is a slot as the ledger leaves it.
type SlotState struct {
	ID       string   `json:"id"`
	Date     Date     `json:"date"`
	Start    Clock    `json:"start"`
	End      Clock    `json:"end"`
	Capacity int      `json:"capacity"`
	Note     string   `json:"note"`
	Closed   bool     `json:"closed"`
	Taken    int      `json:"taken"`
	Admitted int      `json:"admitted"`
	Tickets  []string `json:"tickets"`
}

// Free is the places still available. It counts every ticket that has been
// issued and not voided, paid or not: a ticket holds its places from the
// moment it is issued, because the alternative is two unpaid tickets for the
// same last place.
func (s *SlotState) Free() int { return s.Capacity - s.Taken }

// State is the whole register, derived.
type State struct {
	Slots         map[string]*SlotState
	Tickets       map[string]*TicketState
	TicketsIssued int
}

// Replay derives the whole state from the entries, in order. It is the only
// way any total in this tool is produced.
func Replay(entries []Entry) *State {
	st := &State{Slots: map[string]*SlotState{}, Tickets: map[string]*TicketState{}}
	for _, e := range entries {
		switch e.Kind {
		case KindSlotOpened, KindSlotRevised:
			slot := st.Slots[e.SlotID]
			if slot == nil {
				slot = &SlotState{ID: e.SlotID, Tickets: []string{}}
				st.Slots[e.SlotID] = slot
			}
			slot.Date, slot.Start, slot.End = e.Date, e.Start, e.End
			slot.Capacity, slot.Note = e.Capacity, e.Note

		case KindSlotClosed:
			if slot := st.Slots[e.SlotID]; slot != nil {
				slot.Closed = true
			}

		case KindTicketIssued:
			st.TicketsIssued++
			ticket := &TicketState{
				ID: e.TicketID, SlotID: e.SlotID, Holder: e.Holder,
				Party: e.Party, Places: e.Places, Currency: e.Currency,
				DueMinor: e.AmountMinor, IssuedSeq: e.Seq, IssuedAt: e.RecordedAt,
				AdmittedClock: -1,
			}
			st.Tickets[e.TicketID] = ticket
			if slot := st.Slots[e.SlotID]; slot != nil {
				slot.Taken += e.Places
				slot.Tickets = append(slot.Tickets, e.TicketID)
			}

		case KindPaymentRequested:
			if t := st.Tickets[e.TicketID]; t != nil {
				t.Requested = true
				t.RequestedMinor += e.AmountMinor
				t.Method = e.Method
			}

		case KindPaymentConfirmed:
			if t := st.Tickets[e.TicketID]; t != nil {
				t.ConfirmedMinor += e.AmountMinor
				t.Confirmations++
				if e.Method != "" {
					t.Method = e.Method
				}
			}

		case KindPaymentReversed:
			if t := st.Tickets[e.TicketID]; t != nil {
				t.ReversedMinor += e.AmountMinor
				t.Reversals++
			}

		case KindTicketVoided:
			if t := st.Tickets[e.TicketID]; t != nil && !t.Voided {
				t.Voided, t.VoidReason = true, e.Note
				if slot := st.Slots[t.SlotID]; slot != nil {
					slot.Taken -= t.Places
				}
			}

		case KindAdmitted:
			if t := st.Tickets[e.TicketID]; t != nil && !t.Admitted {
				t.Admitted, t.AdmittedAt, t.AdmittedClock = true, e.RecordedAt, e.ScanAt
				if slot := st.Slots[t.SlotID]; slot != nil {
					slot.Admitted += t.Places
				}
			}

		case KindAdmissionRefused:
			if t := st.Tickets[e.TicketID]; t != nil {
				t.RefusedScans++
			}
		}
	}
	return st
}

// SlotList returns the slots in clock order: earliest day and time first.
func (s *State) SlotList() []*SlotState {
	out := make([]*SlotState, 0, len(s.Slots))
	for _, slot := range s.Slots {
		out = append(out, slot)
	}
	sort.Slice(out, func(i, j int) bool {
		if c := out[i].Date.Compare(out[j].Date); c != 0 {
			return c < 0
		}
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// TicketList returns tickets in the order they were issued.
func (s *State) TicketList() []*TicketState {
	out := make([]*TicketState, 0, len(s.Tickets))
	for _, t := range s.Tickets {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IssuedSeq < out[j].IssuedSeq })
	return out
}

// Takings is the money position for a set of tickets, every figure a sum over
// ledger entries and none of them stored.
type Takings struct {
	Tickets          int   `json:"tickets"`
	Places           int   `json:"places"`
	DueMinor         int64 `json:"dueMinor"`
	RequestedMinor   int64 `json:"requestedMinor"`
	ConfirmedMinor   int64 `json:"confirmedMinor"`
	ReversedMinor    int64 `json:"reversedMinor"`
	NetMinor         int64 `json:"netMinor"`
	OutstandingMinor int64 `json:"outstandingMinor"`
	AwaitingPayment  int   `json:"awaitingPayment"`
	Admissible       int   `json:"admissible"`
	Admitted         int   `json:"admitted"`
	Voided           int   `json:"voided"`
}

// Sum adds up a list of tickets. A voided ticket keeps its money figures —
// money that came in and was refunded is money that moved — but stops counting
// towards places and towards what is outstanding.
func Sum(tickets []*TicketState) Takings {
	var out Takings
	for _, t := range tickets {
		out.Tickets++
		out.RequestedMinor += t.RequestedMinor
		out.ConfirmedMinor += t.ConfirmedMinor
		out.ReversedMinor += t.ReversedMinor
		switch t.Status() {
		case StatusVoided:
			out.Voided++
		case StatusAdmitted:
			out.Admitted++
		case StatusAdmissible:
			out.Admissible++
		default:
			out.AwaitingPayment++
		}
		if t.Voided {
			continue
		}
		out.Places += t.Places
		out.DueMinor += t.DueMinor
		if owed := t.OutstandingMinor(); owed > 0 {
			out.OutstandingMinor += owed
		}
	}
	out.NetMinor = out.ConfirmedMinor - out.ReversedMinor
	return out
}
