package tickets

import (
	"strings"
	"testing"
	"time"
)

const slot10 = "2026-12-20T10:00"

var day = NewDate(2026, time.December, 20)

// gate builds a register with one slot and one adult tariff, and returns it
// with the attraction's key.
func gate(t *testing.T, capacity int) (*Register, *KeyPair) {
	t.Helper()
	reg := New()
	reg.Attraction.Name = "Banaue Viewpoint Association"
	reg.Attraction.Market = Philippines
	if err := reg.PutTariff(Tariff{Code: "adult", Label: "Adult", PriceMinor: 15000}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.OpenSlot(day, 600, 630, capacity, ""); err != nil {
		t.Fatal(err)
	}
	key, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return reg, key
}

func issueOne(t *testing.T, reg *Register, key *KeyPair, heads int) *Issued {
	t.Helper()
	issued, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: "adult", Count: heads}}, Rail: "cash"}, key)
	if err != nil {
		t.Fatal(err)
	}
	return issued
}

func confirm(t *testing.T, reg *Register, id string, minor int64) {
	t.Helper()
	if _, err := reg.ConfirmPayment(Confirmation{TicketID: id, AmountMinor: minor,
		Rail: "cash", ConfirmedBy: "Lito", Seen: true, OccurredOn: day}); err != nil {
		t.Fatal(err)
	}
}

// ---------- capacity ----------

func TestCapacityIsEnforcedAtIssue(t *testing.T) {
	reg, key := gate(t, 4)
	issueOne(t, reg, key, 3)
	if slot := reg.State().Slots[slot10]; slot.Free() != 1 {
		t.Fatalf("free = %d, want 1", slot.Free())
	}
	// A party of two cannot take the one remaining place.
	if _, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: "adult", Count: 2}}, Rail: "cash"}, key); err == nil {
		t.Fatal("a party larger than the places left was admitted")
	} else if !strings.Contains(err.Error(), "1 place(s) left") {
		t.Fatalf("the refusal should say how many places are left, got %q", err)
	}
	// One more fits exactly.
	issueOne(t, reg, key, 1)
	if _, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: "adult", Count: 1}}, Rail: "cash"}, key); err == nil {
		t.Fatal("a full slot sold another ticket")
	} else if !strings.Contains(err.Error(), "full") {
		t.Fatalf("a full slot should say so, got %q", err)
	}
}

// An unpaid ticket still holds its place. The alternative — releasing the
// place until the money arrives — lets two unpaid tickets be sold for the same
// seat, which is the oversell this tool exists to prevent.
func TestAnUnpaidTicketStillHoldsItsPlace(t *testing.T) {
	reg, key := gate(t, 1)
	issued := issueOne(t, reg, key, 1)
	if issued.Ticket.Status() != StatusAwaitingPayment {
		t.Fatalf("status %s", issued.Ticket.Status())
	}
	if _, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: "adult", Count: 1}}, Rail: "cash"}, key); err == nil {
		t.Fatal("an unpaid ticket released its place")
	}
	// Voiding it gives the place back, which is the documented way out.
	if _, err := reg.VoidTicket(issued.Ticket.ID, "did not pay, left the counter", "Lito"); err != nil {
		t.Fatal(err)
	}
	issueOne(t, reg, key, 1)
}

func TestClosedSlotStopsSelling(t *testing.T) {
	reg, key := gate(t, 10)
	issued := issueOne(t, reg, key, 1)
	if _, err := reg.CloseSlot(slot10); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: "adult", Count: 1}}, Rail: "cash"}, key); err == nil {
		t.Fatal("a closed slot sold a ticket")
	}
	// But a ticket already issued against it still gets in.
	confirm(t, reg, issued.Ticket.ID, 15000)
	result, err := reg.Scan(mustCode(t, reg, issued.Ticket.ID, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatalf("closing a slot must not cancel its tickets: %s", result.Headline)
	}
}

func TestSlotCannotBeCutBelowWhatIsSold(t *testing.T) {
	reg, key := gate(t, 10)
	issueOne(t, reg, key, 6)
	if _, err := reg.ReviseSlot(slot10, 4, ""); err == nil {
		t.Fatal("capacity was cut below the places already taken")
	} else if !strings.Contains(err.Error(), "void 2 ticket-holders") {
		t.Fatalf("the refusal should say what to do, got %q", err)
	}
	if _, err := reg.ReviseSlot(slot10, 8, "one guide short today"); err != nil {
		t.Fatal(err)
	}
	if slot := reg.State().Slots[slot10]; slot.Capacity != 8 || slot.Free() != 2 {
		t.Fatalf("after revision: capacity %d, free %d", slot.Capacity, slot.Free())
	}
}

func TestTwoSlotsCannotStartAtTheSameMoment(t *testing.T) {
	reg, _ := gate(t, 10)
	if _, err := reg.OpenSlot(day, 600, 700, 5, ""); err == nil {
		t.Fatal("two slots started at the same moment")
	}
}

func TestSlotWindowIsValidated(t *testing.T) {
	reg, _ := gate(t, 10)
	cases := []struct {
		name       string
		date       Date
		start, end Clock
		capacity   int
	}{
		{"no date", Date{}, 600, 630, 10},
		{"end before start", day, 700, 600, 10},
		{"zero length", day, 700, 700, 10},
		{"no capacity", day, 800, 830, 0},
		{"absurd capacity", day, 900, 930, MaxCapacity + 1},
		{"no times", day, -1, -1, 10},
	}
	for _, tc := range cases {
		if _, err := reg.OpenSlot(tc.date, tc.start, tc.end, tc.capacity, ""); err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
}

// ---------- tariffs and the party ----------

// Trap 12: a selection arriving from a form is validated against the tariff
// list, not trusted. A placeholder option that submitted its own label text
// must be refused, not read as a zero-priced head.
func TestUnknownTariffIsRefusedNotPricedAtZero(t *testing.T) {
	reg, key := gate(t, 10)
	for _, code := range []string{"", "— choose a rate —", "senior", "adult;free", "Adult Admission"} {
		if _, err := reg.Issue(IssueRequest{SlotID: slot10,
			Party: []PartyRequest{{TariffCode: code, Count: 1}}, Rail: "cash"}, key); err == nil {
			t.Errorf("tariff %q was accepted", code)
		}
	}
	// " ADULT " with surrounding space and capitals is the same tariff, and is.
	if _, err := reg.Issue(IssueRequest{SlotID: slot10,
		Party: []PartyRequest{{TariffCode: " Adult ", Count: 1}}, Rail: "cash"}, key); err != nil {
		t.Fatalf("a tariff code typed with space and capitals should still match: %v", err)
	}
}

// A price change does not reach back into tickets already issued.
func TestIssuedTicketKeepsThePriceItWasSoldAt(t *testing.T) {
	reg, key := gate(t, 10)
	issued := issueOne(t, reg, key, 2)
	if issued.Ticket.DueMinor != 30000 {
		t.Fatalf("due %d", issued.Ticket.DueMinor)
	}
	if err := reg.PutTariff(Tariff{Code: "adult", Label: "Adult", PriceMinor: 20000}); err != nil {
		t.Fatal(err)
	}
	again := reg.State().Tickets[issued.Ticket.ID]
	if again.DueMinor != 30000 || again.Party[0].PriceMinor != 15000 {
		t.Fatalf("a price change rewrote a ticket already sold: due %d, line price %d", again.DueMinor, again.Party[0].PriceMinor)
	}
}

func TestATicketNeedsSomebodyOnIt(t *testing.T) {
	reg, key := gate(t, 10)
	for _, party := range [][]PartyRequest{
		nil,
		{{TariffCode: "adult", Count: 0}},
		{{TariffCode: "adult", Count: -1}},
		{{TariffCode: "adult", Count: MaxPlacesPerTicket + 1}},
	} {
		if _, err := reg.Issue(IssueRequest{SlotID: slot10, Party: party, Rail: "cash"}, key); err == nil {
			t.Errorf("party %v was accepted", party)
		}
	}
}

// ---------- payment ----------

// The tool must never mark a ticket paid by itself. Issuing prepares a request
// and nothing more.
func TestIssuingNeverMarksATicketPaid(t *testing.T) {
	reg, key := gate(t, 10)
	issued := issueOne(t, reg, key, 1)
	if issued.Ticket.PaymentConfirmed() {
		t.Fatal("a ticket was paid before any money arrived")
	}
	if issued.Ticket.ConfirmedMinor != 0 {
		t.Fatal("issuing recorded money")
	}
	if issued.Payment == nil || !strings.Contains(issued.Payment.Warning, "does not take or check payments") {
		t.Fatal("a payment request must carry the standing warning")
	}
	// A payment-requested entry exists and says what it is.
	var found bool
	for _, e := range reg.Entries {
		if e.Kind == KindPaymentRequested {
			found = true
			if e.Note != "payment requested — not received" {
				t.Fatalf("the request entry reads %q", e.Note)
			}
		}
		if e.Kind == KindPaymentConfirmed {
			t.Fatal("issuing a ticket appended a payment-confirmed entry")
		}
	}
	if !found {
		t.Fatal("no payment-requested entry was recorded")
	}
}

// Confirmation is an explicit human act with a name against it.
func TestConfirmationNeedsAPersonWhoLooked(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID

	bad := []struct {
		name string
		c    Confirmation
	}{
		{"nobody ticked the box", Confirmation{TicketID: id, AmountMinor: 15000, Rail: "cash", ConfirmedBy: "Lito"}},
		{"nobody named", Confirmation{TicketID: id, AmountMinor: 15000, Rail: "cash", Seen: true}},
		{"no amount", Confirmation{TicketID: id, Rail: "cash", ConfirmedBy: "Lito", Seen: true}},
		{"unknown rail", Confirmation{TicketID: id, AmountMinor: 15000, Rail: "paypal", ConfirmedBy: "Lito", Seen: true}},
		{"no such ticket", Confirmation{TicketID: "T-9999", AmountMinor: 15000, Rail: "cash", ConfirmedBy: "Lito", Seen: true}},
	}
	for _, tc := range bad {
		if _, err := reg.ConfirmPayment(tc.c); err == nil {
			t.Errorf("%s: the confirmation was accepted", tc.name)
		}
	}
	if reg.State().Tickets[id].PaymentConfirmed() {
		t.Fatal("a rejected confirmation still marked the ticket paid")
	}
}

// The recording time and the operator's assertion of when the money arrived
// are separate fields.
func TestConfirmationKeepsRecordingTimeApartFromTheAssertedDay(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	yesterday := NewDate(2026, time.December, 19)
	if _, err := reg.ConfirmPayment(Confirmation{TicketID: id, AmountMinor: 15000, Rail: "gcash",
		Reference: "GC-77231", ConfirmedBy: "Lito", Seen: true, OccurredOn: yesterday}); err != nil {
		t.Fatal(err)
	}
	var e Entry
	for _, candidate := range reg.Entries {
		if candidate.Kind == KindPaymentConfirmed {
			e = candidate
		}
	}
	if e.OccurredOn.Compare(yesterday) != 0 {
		t.Fatalf("the asserted day is %s, want %s", e.OccurredOn, yesterday)
	}
	if e.RecordedAt == "" || strings.HasPrefix(e.RecordedAt, yesterday.String()) {
		t.Fatalf("RecordedAt is the machine clock, not the asserted day: %q", e.RecordedAt)
	}
	if e.ConfirmedBy != "Lito" || e.Reference != "GC-77231" {
		t.Fatalf("who confirmed it and against what must be recorded: %+v", e)
	}
}

func TestRefundIsANewEntryNotAnEdit(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	before := len(reg.Entries)
	confirmSeq := reg.lastConfirmation(id)

	if _, err := reg.ReversePayment(id, 15000, "slot cancelled, weather", "Lito", day); err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != before+1 {
		t.Fatal("a refund should append exactly one entry")
	}
	refund := reg.Entries[len(reg.Entries)-1]
	if refund.Kind != KindPaymentReversed || refund.Supersedes != confirmSeq {
		t.Fatalf("the refund should name the confirmation it reverses: %+v", refund)
	}
	if reg.Entries[confirmSeq-1].Kind != KindPaymentConfirmed || reg.Entries[confirmSeq-1].AmountMinor != 15000 {
		t.Fatal("the original confirmation was changed")
	}
	// Over-refunding is refused.
	if _, err := reg.ReversePayment(id, 1, "again", "Lito", day); err == nil {
		t.Fatal("a refund beyond what was received was allowed")
	}
	if _, err := reg.ReversePayment("T-9999", 100, "x", "Lito", day); err == nil {
		t.Fatal("a refund against no ticket was allowed")
	}
}

func TestVoidAndAdmissionAreMutuallyExclusive(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	if _, err := reg.VoidTicket(id, "", "Lito"); err == nil {
		t.Fatal("a void with no reason was accepted")
	}
	result, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatalf("scan refused: %s / %s", result.Outcome, result.Detail)
	}
	if _, err := reg.VoidTicket(id, "changed my mind", "Lito"); err == nil {
		t.Fatal("an admitted ticket was voided — the visit already happened")
	}
}

// ---------- the gate ----------

func mustCode(t *testing.T, reg *Register, id string, key *KeyPair) string {
	t.Helper()
	code, err := reg.CodeFor(id, key)
	if err != nil {
		t.Fatal(err)
	}
	return code.Text()
}

func TestGateAdmitsAGoodTicketOnce(t *testing.T) {
	reg, key := gate(t, 10)
	issued := issueOne(t, reg, key, 2)
	id := issued.Ticket.ID
	confirm(t, reg, id, 30000)

	first, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 600)
	if err != nil {
		t.Fatal(err)
	}
	if !first.OK || first.Outcome != ScanAdmitted {
		t.Fatalf("a paid ticket inside its window was refused: %s / %s", first.Outcome, first.Detail)
	}
	if !strings.Contains(first.Headline, "ADMIT 2") {
		t.Fatalf("the gate should say how many people to let in, got %q", first.Headline)
	}
	if slot := reg.State().Slots[slot10]; slot.Admitted != 2 {
		t.Fatalf("the slot records %d admitted, want 2", slot.Admitted)
	}

	// THE DOUBLE SCAN. A scanned ticket is spent.
	second, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 610)
	if err != nil {
		t.Fatal(err)
	}
	if second.OK {
		t.Fatal("the same ticket was admitted twice")
	}
	if second.Outcome != ScanAlreadyAdmitted {
		t.Fatalf("outcome %s, want %s", second.Outcome, ScanAlreadyAdmitted)
	}
	if !strings.Contains(second.Headline, "REFUSED") || !strings.Contains(second.Detail, "10:00") {
		t.Fatalf("the refusal should be loud and name the first admission: %q / %q", second.Headline, second.Detail)
	}
	if got := reg.State().Slots[slot10].Admitted; got != 2 {
		t.Fatalf("a refused second scan changed the head count to %d", got)
	}
}

func TestGateRefusesATamperedTicket(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)

	code, err := reg.CodeFor(id, key)
	if err != nil {
		t.Fatal(err)
	}
	// The bearer edits the places up from one to nine and keeps the signature.
	tampered := code
	tampered.Places = 9
	result, err := reg.Scan(tampered.Text(), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanSignatureBad {
		t.Fatalf("a tampered ticket gave %s: %s", result.Outcome, result.Detail)
	}
	if !strings.Contains(result.Headline, "altered") {
		t.Fatalf("the refusal should say it was altered, got %q", result.Headline)
	}
	// The ticket itself is untouched and still admissible on its real code.
	good, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if !good.OK {
		t.Fatalf("the real ticket stopped working: %s", good.Detail)
	}
}

func TestGateRefusesATicketSignedByAnotherKey(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)

	impostor, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	code, _ := reg.CodeFor(id, key)
	forged := code.Sign(impostor)

	result, err := reg.Scan(forged.Text(), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanOtherKey {
		t.Fatalf("a ticket signed elsewhere gave %s: %s", result.Outcome, result.Detail)
	}
	if !strings.Contains(result.Detail, impostor.Fingerprint()) || !strings.Contains(result.Detail, key.Fingerprint()) {
		t.Fatalf("the refusal should name both fingerprints, got %q", result.Detail)
	}
}

func TestGateRefusesAnUnpaidTicket(t *testing.T) {
	reg, key := gate(t, 10)
	issued := issueOne(t, reg, key, 2) // ₱300 due, nothing confirmed
	id := issued.Ticket.ID

	result, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanPaymentNotConfirmed {
		t.Fatalf("an unpaid ticket gave %s: %s", result.Outcome, result.Detail)
	}
	if !strings.Contains(result.Detail, "₱300") || !strings.Contains(result.Detail, "A payment request is not a payment") {
		t.Fatalf("the refusal should name the amount and why: %q", result.Detail)
	}
	if result.Action == "" {
		t.Fatal("a refusal must say what to do next")
	}

	// Part payment is still not payment.
	confirm(t, reg, id, 20000)
	partial, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if partial.OK || partial.Outcome != ScanPaymentNotConfirmed {
		t.Fatalf("a part-paid ticket was admitted: %s", partial.Outcome)
	}

	// Once the rest arrives, in it goes.
	confirm(t, reg, id, 10000)
	full, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if !full.OK {
		t.Fatalf("a fully paid ticket was refused: %s", full.Detail)
	}
}

func TestGateRefusesOutsideTheEntryWindow(t *testing.T) {
	reg, key := gate(t, 10) // slot 10:00–10:30, grace 10 before / 15 after
	cases := []struct {
		name string
		on   Date
		at   Clock
		ok   bool
	}{
		{"an hour early", day, 540, false},
		{"eleven minutes early, outside the ten-minute grace", day, 589, false},
		{"ten minutes early, inside the grace", day, 590, true},
		{"on time", day, 600, true},
		{"at the end of the slot", day, 630, true},
		{"fifteen minutes after, inside the grace", day, 645, true},
		{"sixteen minutes after", day, 646, false},
		{"the next day", NewDate(2026, time.December, 21), 600, false},
		{"the day before", NewDate(2026, time.December, 19), 600, false},
	}
	for _, tc := range cases {
		fresh, freshKey := gate(t, 10)
		id := issueOne(t, fresh, freshKey, 1).Ticket.ID
		confirm(t, fresh, id, 15000)
		result, err := fresh.Scan(mustCode(t, fresh, id, freshKey), freshKey.Public(), tc.on, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if result.OK != tc.ok {
			t.Errorf("%s (%s %s): ok = %v, want %v (%s)", tc.name, tc.on, tc.at, result.OK, tc.ok, result.Detail)
		}
		if !tc.ok && result.Outcome != ScanOutsideWindow {
			t.Errorf("%s: outcome %s, want %s", tc.name, result.Outcome, ScanOutsideWindow)
		}
	}
	_ = reg
	_ = key
}

func TestGraceOfZeroMakesTheWindowExact(t *testing.T) {
	reg, key := gate(t, 10)
	reg.Attraction.GraceBefore, reg.Attraction.GraceAfter = 0, 0
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	if result, _ := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 599); result.OK {
		t.Fatal("one minute early was admitted with no grace set")
	}
}

func TestGateRefusesAVoidedTicket(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	code := mustCode(t, reg, id, key)
	if _, err := reg.VoidTicket(id, "double booked by the office", "Lito"); err != nil {
		t.Fatal(err)
	}
	result, err := reg.Scan(code, key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanVoided {
		t.Fatalf("a voided ticket gave %s", result.Outcome)
	}
	if !strings.Contains(result.Detail, "double booked by the office") {
		t.Fatalf("the refusal should carry the reason recorded, got %q", result.Detail)
	}
}

// A correctly signed ticket that this register has never heard of is refused.
// This is the dangerous case: the cryptography is fine and only the absence of
// a record is wrong, so an empty lookup must never read as "all clear".
func TestGateRefusesATicketNotInThisRegister(t *testing.T) {
	reg, key := gate(t, 10)
	orphan := TicketCode{TicketID: "T-4242", SlotID: slot10, Date: day,
		Start: 600, End: 630, Places: 1, AmountMinor: 15000, Currency: "PHP"}.Sign(key)

	result, err := reg.Scan(orphan.Text(), key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanUnknownTicket {
		t.Fatalf("a ticket with no record was handled as %s: %s", result.Outcome, result.Detail)
	}
	if !strings.Contains(result.Action, "Do not admit on the signature alone") {
		t.Fatalf("the refusal should say why a valid signature is not enough, got %q", result.Action)
	}
}

func TestGateRefusesAnythingItCannotRead(t *testing.T) {
	reg, key := gate(t, 10)
	for _, text := range []string{"", "https://example.test/x", "upi://pay?pa=a@b&am=1.00"} {
		result, err := reg.Scan(text, key.Public(), day, 605)
		if err != nil {
			t.Fatal(err)
		}
		if result.OK || result.Outcome != ScanUnreadable {
			t.Errorf("%q gave %s", text, result.Outcome)
		}
		if !strings.Contains(result.Headline, "REFUSED") {
			t.Errorf("%q: quiet refusal %q", text, result.Headline)
		}
	}
}

func TestGateWithNoKeyRefusesRatherThanAdmits(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	result, err := reg.Scan(mustCode(t, reg, id, key), nil, day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanNoKey {
		t.Fatalf("a gate with no key gave %s", result.Outcome)
	}
}

// Every refusal is written down. A gate that discards them leaves nothing to
// look at when the head count and the takings disagree.
func TestEveryRefusalIsRecorded(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	before := len(reg.Entries)
	if _, err := reg.Scan(mustCode(t, reg, id, key), key.Public(), day, 605); err != nil {
		t.Fatal(err)
	} // refused: unpaid
	if _, err := reg.Scan("not a ticket", key.Public(), day, 605); err != nil {
		t.Fatal(err)
	} // refused: unreadable
	if len(reg.Entries) != before+2 {
		t.Fatalf("%d refusals recorded, want 2", len(reg.Entries)-before)
	}
	last := reg.Entries[len(reg.Entries)-1]
	if last.Kind != KindAdmissionRefused || last.Outcome != string(ScanUnreadable) {
		t.Fatalf("the refusal entry is %+v", last)
	}
	if reg.State().Tickets[id].RefusedScans != 1 {
		t.Fatal("the ticket should show that it was turned away")
	}
	if result := reg.Verify(); !result.OK {
		t.Fatalf("the chain broke recording refusals: %s", result.Detail)
	}
}

// If the data file is edited to change a ticket, the signed ticket and the
// register disagree and the gate says so rather than trusting either.
func TestGateCatchesARegisterThatDisagreesWithTheTicket(t *testing.T) {
	reg, key := gate(t, 10)
	id := issueOne(t, reg, key, 1).Ticket.ID
	confirm(t, reg, id, 15000)
	code := mustCode(t, reg, id, key)

	for i := range reg.Entries {
		if reg.Entries[i].Kind == KindTicketIssued {
			reg.Entries[i].Places = 8 // somebody edited the file
		}
	}
	result, err := reg.Scan(code, key.Public(), day, 605)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Outcome != ScanRegisterMismatch {
		t.Fatalf("outcome %s: %s", result.Outcome, result.Detail)
	}
	if !strings.Contains(result.Action, "Ledger tab") {
		t.Fatalf("the gate should point at the ledger check, got %q", result.Action)
	}
}
