package tickets

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// chained builds a short ledger by the only route entries are ever created.
func chained(t *testing.T) *Register {
	t.Helper()
	reg := New()
	reg.Attraction.Name = "Hill Cave Trust"
	if err := reg.PutTariff(Tariff{Code: "adult", Label: "Adult", PriceMinor: 15000}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.OpenSlot(NewDate(2026, time.December, 20), 600, 630, 12, "guided"); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestChainVerifiesWhatItWrote(t *testing.T) {
	reg := chained(t)
	key, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := reg.Issue(IssueRequest{
			SlotID: "2026-12-20T10:00",
			Party:  []PartyRequest{{TariffCode: "adult", Count: 2}},
			Rail:   "cash",
		}, key); err != nil {
			t.Fatal(err)
		}
	}
	result := reg.Verify()
	if !result.OK {
		t.Fatalf("a chain this tool wrote should verify: %s", result.Detail)
	}
	if result.Entries != len(reg.Entries) {
		t.Fatalf("verified %d entries, ledger has %d", result.Entries, len(reg.Entries))
	}
	if result.BreakSeq != 0 {
		t.Fatalf("a clean chain should name no break, got seq %d", result.BreakSeq)
	}
}

// The point of the chain: an entry edited in the file is named, by position, as
// the place the chain breaks. This mutates a SERIALISED entry, which is what an
// operator with a text editor and a motive actually does.
func TestChainNamesTheAlteredEntry(t *testing.T) {
	reg := chained(t)
	key, _ := NewKeyPair()
	for range 3 {
		if _, err := reg.Issue(IssueRequest{
			SlotID: "2026-12-20T10:00",
			Party:  []PartyRequest{{TariffCode: "adult", Count: 1}},
			Rail:   "cash",
		}, key); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}

	// Somebody doubles the party on the second ticket to let an extra person
	// in on the same ticket.
	edited := strings.Replace(string(raw), `"places":1`, `"places":2`, 1)
	if edited == string(raw) {
		t.Fatal("test fixture did not contain the field it meant to change")
	}
	var tampered Register
	if err := json.Unmarshal([]byte(edited), &tampered); err != nil {
		t.Fatal(err)
	}
	result := tampered.Verify()
	if result.OK {
		t.Fatal("an altered entry verified clean — the chain is not doing anything")
	}
	if !strings.Contains(result.Detail, "altered after it was written") {
		t.Fatalf("the break should say what happened, got %q", result.Detail)
	}
	if result.BreakSeq == 0 {
		t.Fatal("the break should name the entry")
	}
	if got := tampered.Entries[result.BreakIndex].Seq; got != result.BreakSeq {
		t.Fatalf("BreakIndex %d points at entry %d, not %d", result.BreakIndex, got, result.BreakSeq)
	}
}

// Removing an entry from the middle breaks the numbering, which is caught
// before any hash is even recomputed.
func TestChainCatchesARemovedEntry(t *testing.T) {
	reg := chained(t)
	key, _ := NewKeyPair()
	for range 3 {
		if _, err := reg.Issue(IssueRequest{SlotID: "2026-12-20T10:00",
			Party: []PartyRequest{{TariffCode: "adult", Count: 1}}, Rail: "cash"}, key); err != nil {
			t.Fatal(err)
		}
	}
	cut := append([]Entry{}, reg.Entries[:2]...)
	cut = append(cut, reg.Entries[3:]...)
	result := VerifyChain(cut)
	if result.OK {
		t.Fatal("a ledger with a row removed from the middle verified clean")
	}
	if !strings.Contains(result.Detail, "removed, inserted or renumbered") {
		t.Fatalf("unhelpful detail: %q", result.Detail)
	}
}

// Trap 13: an entry carries the canonical form it was written under, and a
// build that does not know that form says so instead of calling the chain
// broken for the wrong reason.
func TestUnknownCanonicalVersionIsNamedNotGuessed(t *testing.T) {
	reg := chained(t)
	reg.Entries[0].Version = "omsme-timed-entry-ledger-entry/99"
	result := reg.Verify()
	if result.OK {
		t.Fatal("an entry written under an unknown canonical form cannot be verified")
	}
	if !strings.Contains(result.Detail, "does not know how to re-hash") {
		t.Fatalf("the reason should name the version problem, got %q", result.Detail)
	}

	reg2 := chained(t)
	reg2.Entries[0].Version = ""
	if detail := reg2.Verify().Detail; !strings.Contains(detail, "no version tag") {
		t.Fatalf("an untagged entry should say so, got %q", detail)
	}
}

// A length-prefixed canonical form cannot be forged by typing separators into
// a text field.
func TestCanonicalFormIsNotForgeableThroughText(t *testing.T) {
	a := newEntry(KindSlotOpened)
	a.Note = "x;capacity=2:99"
	b := newEntry(KindSlotOpened)
	b.Note = "x"
	b.Capacity = 99
	a.RecordedAt, b.RecordedAt = "fixed", "fixed"
	rawA, err := a.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := b.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if string(rawA) == string(rawB) {
		t.Fatal("two different entries produced identical canonical bytes")
	}
	if !strings.HasPrefix(string(rawA), EntryCanonicalVersion+"\n") {
		t.Fatal("the canonical form must start with its version tag")
	}
}

// Every total is replayed. This pins that money is a sum over entries and that
// a reversal is subtracted rather than deleting the confirmation.
func TestReplayDerivesEveryTotal(t *testing.T) {
	reg := chained(t)
	key, _ := NewKeyPair()
	issued, err := reg.Issue(IssueRequest{SlotID: "2026-12-20T10:00",
		Party: []PartyRequest{{TariffCode: "adult", Count: 2}}, Rail: "cash"}, key)
	if err != nil {
		t.Fatal(err)
	}
	id := issued.Ticket.ID
	if issued.Ticket.DueMinor != 30000 {
		t.Fatalf("due = %d, want 30000", issued.Ticket.DueMinor)
	}
	if issued.Ticket.Status() != StatusAwaitingPayment {
		t.Fatalf("a brand new ticket is awaiting payment, got %s", issued.Ticket.Status())
	}

	if _, err := reg.ConfirmPayment(Confirmation{TicketID: id, AmountMinor: 30000,
		Rail: "cash", ConfirmedBy: "Rani", Seen: true}); err != nil {
		t.Fatal(err)
	}
	t1 := reg.State().Tickets[id]
	if t1.NetConfirmedMinor() != 30000 || !t1.PaymentConfirmed() {
		t.Fatalf("after confirming: net %d, confirmed %v", t1.NetConfirmedMinor(), t1.PaymentConfirmed())
	}
	if t1.Status() != StatusAdmissible {
		t.Fatalf("a confirmed ticket is admissible, got %s", t1.Status())
	}

	if _, err := reg.ReversePayment(id, 10000, "party of three became two", "Rani", Date{}); err != nil {
		t.Fatal(err)
	}
	t2 := reg.State().Tickets[id]
	if t2.ConfirmedMinor != 30000 {
		t.Fatalf("a reversal must not erase the confirmation: confirmed = %d", t2.ConfirmedMinor)
	}
	if t2.ReversedMinor != 10000 || t2.NetConfirmedMinor() != 20000 {
		t.Fatalf("reversed %d, net %d", t2.ReversedMinor, t2.NetConfirmedMinor())
	}
	if t2.OutstandingMinor() != 10000 {
		t.Fatalf("outstanding = %d, want 10000", t2.OutstandingMinor())
	}
	if t2.PaymentConfirmed() {
		t.Fatal("a ticket refunded below its price is no longer covered")
	}

	// And the chain still verifies: corrections are appended, never edited in.
	if result := reg.Verify(); !result.OK {
		t.Fatalf("chain broke after a reversal: %s", result.Detail)
	}
}

func TestTakingsAreSumsOverTickets(t *testing.T) {
	reg := chained(t)
	key, _ := NewKeyPair()
	var ids []string
	for range 3 {
		issued, err := reg.Issue(IssueRequest{SlotID: "2026-12-20T10:00",
			Party: []PartyRequest{{TariffCode: "adult", Count: 1}}, Rail: "cash"}, key)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, issued.Ticket.ID)
	}
	for _, id := range ids[:2] {
		if _, err := reg.ConfirmPayment(Confirmation{TicketID: id, AmountMinor: 15000,
			Rail: "cash", ConfirmedBy: "Rani", Seen: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.VoidTicket(ids[2], "visitor left the queue", "Rani"); err != nil {
		t.Fatal(err)
	}

	sum := Sum(reg.State().TicketList())
	if sum.Tickets != 3 || sum.Voided != 1 || sum.Admissible != 2 {
		t.Fatalf("counts: %+v", sum)
	}
	if sum.Places != 2 {
		t.Fatalf("a voided ticket must not count towards places, got %d", sum.Places)
	}
	if sum.NetMinor != 30000 || sum.OutstandingMinor != 0 {
		t.Fatalf("net %d, outstanding %d", sum.NetMinor, sum.OutstandingMinor)
	}
	// And the place went back to the slot.
	if slot := reg.State().Slots["2026-12-20T10:00"]; slot.Taken != 2 || slot.Free() != 10 {
		t.Fatalf("after a void the slot holds %d of %d", slot.Taken, slot.Capacity)
	}
}

func TestFreeAdmissionIsNeverCalledPaid(t *testing.T) {
	reg := chained(t)
	key, _ := NewKeyPair()
	if err := reg.PutTariff(Tariff{Code: "guide", Label: "Guide", PriceMinor: 0}); err != nil {
		t.Fatal(err)
	}
	issued, err := reg.Issue(IssueRequest{SlotID: "2026-12-20T10:00",
		Party: []PartyRequest{{TariffCode: "guide", Count: 1}}, Rail: "cash"}, key)
	if err != nil {
		t.Fatal(err)
	}
	ticket := issued.Ticket
	if !ticket.FreeAdmission() {
		t.Fatal("a ticket with nothing due is a free admission")
	}
	if !ticket.PaymentConfirmed() {
		t.Fatal("a ticket with nothing due is covered")
	}
	if ticket.ConfirmedMinor != 0 {
		t.Fatal("a free ticket must not record money that never moved")
	}
}
