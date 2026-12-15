package tickets

import (
	"errors"
	"fmt"
	"strings"
)

// Register is the whole data file: the attraction's settings, its named
// tariffs, and the append-only ledger.
//
// CONCURRENCY. Every method on Register that appends an entry assumes the
// caller holds an exclusive lock on it. The Store above this package provides
// that lock and holds it across the whole of a write, which is what makes
// Issue's capacity check safe: a Go net/http server handles requests
// concurrently, so two visitors clicking for the last place arrive in two
// goroutines at the same instant. A read of "places left" followed by a
// separate write would let both through. Here the free-places check and the
// appending of the ticket happen inside one critical section, so the second
// request sees the first one's ticket and is refused.
//
// THE LIMIT OF THAT GUARANTEE, STATED PLAINLY. The lock is a mutex inside one
// running process. ONE running instance of this tool cannot oversell a slot.
// TWO instances pointed at the same data file would each take the last place,
// because neither can see the other's lock, and the second save would overwrite
// the first. Run one instance per attraction. If you need two counters, point
// the second one's browser at the first one's address rather than starting a
// second copy of the program.
type Register struct {
	Attraction Attraction `json:"attraction"`
	Tariffs    []Tariff   `json:"tariffs"`
	Entries    []Entry    `json:"entries"`
}

// Attraction is everything about the place that is not a ledger entry.
type Attraction struct {
	Name        string `json:"name"`
	Market      Market `json:"market"`
	Place       string `json:"place"`
	UPIVPA      string `json:"upiVpa"`
	QRPhPayload string `json:"qrPhPayload"`
	WalletNo    string `json:"walletNumber"`
	// GraceBefore and GraceAfter widen the entry window, in minutes. They are
	// this tool's own convention and the operator's to set: see params.go.
	GraceBefore int `json:"graceBeforeMinutes"`
	GraceAfter  int `json:"graceAfterMinutes"`
}

// Tariff is one named rate. Prices are the attraction's own; this tool ships
// none and asserts none.
//
// A tariff's price is copied onto a ticket at the moment it is issued, so
// changing a price here never changes what an already-issued ticket says it
// cost. That is deliberate: a ticket is a receipt.
type Tariff struct {
	Code       string `json:"code"`
	Label      string `json:"label"`
	PriceMinor int64  `json:"priceMinor"`
	Note       string `json:"note"`
}

// New starts an empty register with a starting set of tariffs whose prices are
// all zero — because a price this tool invented would be worse than no price.
func New() *Register {
	return &Register{
		Attraction: Attraction{
			Market:      India,
			GraceBefore: GraceBeforeDefault,
			GraceAfter:  GraceAfterDefault,
		},
		Tariffs: []Tariff{
			{Code: "adult", Label: "Adult", Note: "Set your own price. This tool ships none."},
			{Code: "child", Label: "Child", Note: "Set your own price, or zero if children are free."},
			{Code: "free", Label: "Free admission", Note: "A guest, a guide, a resident — takes a place, pays nothing."},
		},
		Entries: []Entry{},
	}
}

// Normalise makes a loaded register safe to work with. It never changes a
// ledger entry: entries are what they are, and if one of them is wrong the
// chain says so.
func (r *Register) Normalise() {
	if r.Entries == nil {
		r.Entries = []Entry{}
	}
	if r.Tariffs == nil {
		r.Tariffs = []Tariff{}
	}
	if _, err := ParseMarket(string(r.Attraction.Market)); err != nil {
		r.Attraction.Market = India
	}
	r.Attraction.GraceBefore = clampGrace(r.Attraction.GraceBefore)
	r.Attraction.GraceAfter = clampGrace(r.Attraction.GraceAfter)
}

func clampGrace(v int) int {
	if v < 0 {
		return 0
	}
	if v > MaxGraceMinutes {
		return MaxGraceMinutes
	}
	return v
}

// State replays the ledger. Every total in this tool comes from here.
func (r *Register) State() *State { return Replay(r.Entries) }

// Verify re-walks the hash chain.
func (r *Register) Verify() ChainResult { return VerifyChain(r.Entries) }

// Payee is the attraction's payment details in the form pay.go wants.
func (r *Register) Payee() Payee {
	return Payee{
		Name: r.Attraction.Name, Market: r.Attraction.Market,
		UPIVPA: r.Attraction.UPIVPA, QRPhPayload: r.Attraction.QRPhPayload,
		WalletNo: r.Attraction.WalletNo,
	}
}

// append puts an entry at the end of the ledger, numbering it and chaining it
// to the one before. It is the only way an entry is ever added, and there is
// no counterpart that removes or changes one.
func (r *Register) append(e Entry) (Entry, error) {
	if len(r.Entries) >= MaxEntries {
		return Entry{}, fmt.Errorf("the ledger has reached %d entries, this tool's limit — start a new data file for the new season and keep this one", MaxEntries)
	}
	e.Seq = len(r.Entries) + 1
	if e.Version == "" {
		e.Version = EntryCanonicalVersion
	}
	if len(r.Entries) > 0 {
		e.PrevHash = r.Entries[len(r.Entries)-1].Hash
	}
	hash, err := e.computeHash()
	if err != nil {
		return Entry{}, err
	}
	e.Hash = hash
	r.Entries = append(r.Entries, e)
	return e, nil
}

// ---------- slots ----------

// SlotID is the natural key of a slot: its day and its start time. Two slots
// cannot start at the same moment on the same day, which is what you want.
func SlotID(date Date, start Clock) string { return date.String() + "T" + start.String() }

// OpenSlot puts a timed-entry slot on the register.
func (r *Register) OpenSlot(date Date, start, end Clock, capacity int, note string) (*SlotState, error) {
	if date.Zero() {
		return nil, errors.New("a slot needs a date")
	}
	if !start.Set() || !end.Set() {
		return nil, errors.New("a slot needs a start time and an end time")
	}
	if end <= start {
		return nil, fmt.Errorf("the slot ends at %s, which is not after it starts at %s — a slot that crosses midnight is not something this tool handles", end, start)
	}
	if capacity < 1 || capacity > MaxCapacity {
		return nil, fmt.Errorf("a slot holds between 1 and %d places, not %d", MaxCapacity, capacity)
	}
	state := r.State()
	if len(state.Slots) >= MaxSlots {
		return nil, fmt.Errorf("there are already %d slots on the register, this tool's limit", MaxSlots)
	}
	id := SlotID(date, start)
	if _, exists := state.Slots[id]; exists {
		return nil, fmt.Errorf("a slot already starts at %s on %s", start, date)
	}
	e := newEntry(KindSlotOpened)
	e.SlotID, e.Date, e.Start, e.End = id, date, start, end
	e.Capacity, e.Note = capacity, clip(strings.TrimSpace(note), MaxTextLen)
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Slots[id], nil
}

// ReviseSlot changes a slot's capacity or note by appending a superseding
// entry. The original stays in the ledger.
//
// The window is NOT revisable. Tickets already issued carry the window they
// were signed with, and moving a slot's hours would leave the signed tickets
// and the slot saying different things. Close the slot and open another.
func (r *Register) ReviseSlot(slotID string, capacity int, note string) (*SlotState, error) {
	state := r.State()
	slot := state.Slots[slotID]
	if slot == nil {
		return nil, fmt.Errorf("there is no slot %q on the register", clip(slotID, 40))
	}
	if capacity < 1 || capacity > MaxCapacity {
		return nil, fmt.Errorf("a slot holds between 1 and %d places, not %d", MaxCapacity, capacity)
	}
	if capacity < slot.Taken {
		return nil, fmt.Errorf("%d places are already taken in this slot, so it cannot be cut to %d — void %d ticket-holders' places first, and tell them",
			slot.Taken, capacity, slot.Taken-capacity)
	}
	e := newEntry(KindSlotRevised)
	e.SlotID, e.Date, e.Start, e.End = slot.ID, slot.Date, slot.Start, slot.End
	e.Capacity, e.Note = capacity, clip(strings.TrimSpace(note), MaxTextLen)
	e.Supersedes = r.lastSlotDefinition(slotID)
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Slots[slotID], nil
}

// CloseSlot stops a slot taking new tickets. Tickets already issued against it
// stay valid at the gate — closing a slot is not a way to cancel tickets.
func (r *Register) CloseSlot(slotID string) (*SlotState, error) {
	state := r.State()
	slot := state.Slots[slotID]
	if slot == nil {
		return nil, fmt.Errorf("there is no slot %q on the register", clip(slotID, 40))
	}
	if slot.Closed {
		return slot, nil
	}
	e := newEntry(KindSlotClosed)
	e.SlotID, e.Date, e.Start, e.End = slot.ID, slot.Date, slot.Start, slot.End
	e.Supersedes = r.lastSlotDefinition(slotID)
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Slots[slotID], nil
}

func (r *Register) lastSlotDefinition(slotID string) int {
	for i := len(r.Entries) - 1; i >= 0; i-- {
		e := r.Entries[i]
		if e.SlotID == slotID && (e.Kind == KindSlotOpened || e.Kind == KindSlotRevised) {
			return e.Seq
		}
	}
	return 0
}

// ---------- tariffs ----------

// FindTariff looks a code up. An unknown code is an error naming it, never a
// silent fall-through to a zero price: a selection arriving from a form is
// validated here rather than trusted (trap 12).
func (r *Register) FindTariff(code string) (Tariff, error) {
	for _, t := range r.Tariffs {
		if t.Code == code {
			return t, nil
		}
	}
	return Tariff{}, fmt.Errorf("%q is not one of this attraction's tariffs", clip(code, 40))
}

// PutTariff adds or replaces a named rate. Changing a price here does not
// change any ticket already issued.
func (r *Register) PutTariff(t Tariff) error {
	t.Code = strings.ToLower(strings.TrimSpace(t.Code))
	t.Label = clip(strings.TrimSpace(t.Label), MaxTextLen)
	t.Note = clip(strings.TrimSpace(t.Note), MaxTextLen)
	if t.Code == "" || strings.ContainsAny(t.Code, "|; ") {
		return errors.New("a tariff needs a short code with no spaces, such as adult or child")
	}
	if t.Label == "" {
		return errors.New("a tariff needs a label, which is what the counter sees")
	}
	if t.PriceMinor < 0 || t.PriceMinor > MaxAmountMinor {
		return fmt.Errorf("a tariff price must be between zero and %s", Decimal(MaxAmountMinor))
	}
	for i, existing := range r.Tariffs {
		if existing.Code == t.Code {
			r.Tariffs[i] = t
			return nil
		}
	}
	if len(r.Tariffs) >= MaxTariffs {
		return fmt.Errorf("there are already %d tariffs, this tool's limit", MaxTariffs)
	}
	r.Tariffs = append(r.Tariffs, t)
	return nil
}

// RemoveTariff drops a named rate. Tickets issued at it keep their own copy of
// the label and the price, so the register stays readable afterwards.
func (r *Register) RemoveTariff(code string) error {
	for i, t := range r.Tariffs {
		if t.Code == code {
			r.Tariffs = append(r.Tariffs[:i], r.Tariffs[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("%q is not one of this attraction's tariffs", clip(code, 40))
}

// ---------- issuing a ticket ----------

// PartyRequest is one line of a booking as the counter types it.
type PartyRequest struct {
	TariffCode string `json:"tariffCode"`
	Count      int    `json:"count"`
}

// IssueRequest is a booking.
type IssueRequest struct {
	SlotID string         `json:"slotId"`
	Holder string         `json:"holder"`
	Party  []PartyRequest `json:"party"`
	Rail   string         `json:"rail"`
}

// Issued is everything the counter needs after a ticket is issued: the ticket,
// its signed code, and the payment request that was prepared — which is a
// request and nothing more.
type Issued struct {
	Ticket   *TicketState    `json:"ticket"`
	Slot     *SlotState      `json:"slot"`
	Code     TicketCode      `json:"code"`
	CodeText string          `json:"codeText"`
	Payment  *PaymentRequest `json:"payment"`
}

// Issue validates a booking, enforces the slot's capacity, appends the ticket,
// signs it, and prepares a payment request.
//
// THE CAPACITY GUARD. The free-places check below and the append that follows
// it are one critical section, held by the caller's lock. There is no window
// between them in which another goroutine can take the same place. This is the
// only place in the tool where a ticket comes into existence, so it is the only
// place the guard has to be.
func (r *Register) Issue(req IssueRequest, key *KeyPair) (*Issued, error) {
	state := r.State()
	slot := state.Slots[req.SlotID]
	if slot == nil {
		return nil, fmt.Errorf("there is no slot %q on the register", clip(req.SlotID, 40))
	}
	if slot.Closed {
		return nil, fmt.Errorf("the %s slot on %s is closed and is not selling", slot.Start, slot.Date)
	}

	// Snapshot the tariff prices onto the ticket. A later price change must
	// not alter what an issued ticket says it cost.
	lines := make([]PartyLine, 0, len(req.Party))
	places, amount := 0, int64(0)
	for _, line := range req.Party {
		if line.Count == 0 {
			continue
		}
		if line.Count < 0 {
			return nil, fmt.Errorf("a party line cannot be %d heads", line.Count)
		}
		tariff, err := r.FindTariff(strings.ToLower(strings.TrimSpace(line.TariffCode)))
		if err != nil {
			return nil, err
		}
		lines = append(lines, PartyLine{
			TariffCode: tariff.Code, Label: tariff.Label,
			PriceMinor: tariff.PriceMinor, Count: line.Count,
		})
		places += line.Count
		amount += tariff.PriceMinor * int64(line.Count)
	}
	if places < 1 {
		return nil, errors.New("a ticket needs at least one person on it")
	}
	if places > MaxPlacesPerTicket {
		return nil, fmt.Errorf("one ticket holds up to %d people, not %d — issue a second ticket for the rest", MaxPlacesPerTicket, places)
	}
	if amount > MaxAmountMinor {
		return nil, fmt.Errorf("that comes to more than %s, which is above this tool's limit for one ticket", Decimal(MaxAmountMinor))
	}

	// ---- the check and the issue, with nothing between them ----
	if free := slot.Free(); free < places {
		switch {
		case free <= 0:
			return nil, fmt.Errorf("the %s slot on %s is full: %d of %d places taken. Choose another slot",
				slot.Start, slot.Date, slot.Taken, slot.Capacity)
		default:
			return nil, fmt.Errorf("the %s slot on %s has %d place(s) left and this ticket needs %d. Split the party or choose another slot",
				slot.Start, slot.Date, free, places)
		}
	}

	ticketID := fmt.Sprintf("T-%04d", state.TicketsIssued+1)
	e := newEntry(KindTicketIssued)
	e.TicketID, e.SlotID = ticketID, slot.ID
	e.Date, e.Start, e.End = slot.Date, slot.Start, slot.End
	e.Holder = clip(strings.TrimSpace(req.Holder), MaxTextLen)
	e.Party, e.Places = lines, places
	e.AmountMinor, e.Currency = amount, r.Attraction.Market.Currency()
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	// ---- end of the critical work ----

	after := r.State()
	ticket := after.Tickets[ticketID]
	out := &Issued{Ticket: ticket, Slot: after.Slots[slot.ID]}
	out.Code = r.codeFor(ticket, key)
	out.CodeText = out.Code.Text()

	rail, err := ParseRail(req.Rail)
	if err != nil {
		rail = RailCash
	}
	payment, err := r.RequestPayment(ticketID, rail)
	if err != nil {
		// The ticket exists and holds its places; only the payment request
		// could not be built (no VPA set, say). Say so rather than pretending
		// the whole thing failed, and let the counter take cash.
		return out, fmt.Errorf("ticket %s was issued and is holding %d place(s), but the payment request could not be prepared: %w", ticketID, places, err)
	}
	out.Payment = &payment
	return out, nil
}

// codeFor builds and signs a ticket's code. It is derived, never stored: the
// same ticket and the same key always produce the same code, so a lost
// printout is reprinted rather than reissued.
func (r *Register) codeFor(t *TicketState, key *KeyPair) TicketCode {
	slot := r.State().Slots[t.SlotID]
	code := TicketCode{
		TicketID: t.ID, SlotID: t.SlotID, Places: t.Places,
		AmountMinor: t.DueMinor, Currency: t.Currency,
	}
	if slot != nil {
		code.Date, code.Start, code.End = slot.Date, slot.Start, slot.End
	}
	if key != nil {
		code = code.Sign(key)
	}
	return code
}

// CodeFor reprints a ticket.
func (r *Register) CodeFor(ticketID string, key *KeyPair) (TicketCode, error) {
	t := r.State().Tickets[ticketID]
	if t == nil {
		return TicketCode{}, fmt.Errorf("there is no ticket %q on the register", clip(ticketID, 40))
	}
	return r.codeFor(t, key), nil
}

// ---------- payment ----------

// RequestPayment prepares a link or code and records that it was prepared.
// Recording a request is NOT recording a payment, and the entry kind says so.
func (r *Register) RequestPayment(ticketID string, rail Rail) (PaymentRequest, error) {
	t := r.State().Tickets[ticketID]
	if t == nil {
		return PaymentRequest{}, fmt.Errorf("there is no ticket %q on the register", clip(ticketID, 40))
	}
	if t.Voided {
		return PaymentRequest{}, fmt.Errorf("ticket %s has been voided — do not ask for money against it", ticketID)
	}
	owed := t.OutstandingMinor()
	if owed < 0 {
		owed = 0
	}
	request, err := BuildPaymentRequest(r.Payee(), rail, owed, "Ticket "+ticketID)
	if err != nil {
		return request, err
	}
	e := newEntry(KindPaymentRequested)
	e.TicketID, e.SlotID = t.ID, t.SlotID
	e.AmountMinor, e.Currency = owed, t.Currency
	e.Method = string(rail)
	e.Note = "payment requested — not received"
	if _, err := r.append(e); err != nil {
		return request, err
	}
	return request, nil
}

// Confirmation is the operator's own assertion that money arrived.
type Confirmation struct {
	TicketID    string `json:"ticketId"`
	AmountMinor int64  `json:"amountMinor"`
	Rail        string `json:"rail"`
	Reference   string `json:"reference"`
	ConfirmedBy string `json:"confirmedBy"`
	OccurredOn  Date   `json:"occurredOn"`
	Note        string `json:"note"`
	// Seen must be true. It is the checkbox on the form reading "I have
	// looked at the attraction's own bank or wallet app and the money is
	// there." The tool cannot check that, which is exactly why it is asked
	// for as a separate, explicit act rather than inferred from a button.
	Seen bool `json:"seen"`
}

// ConfirmPayment records that an operator saw the money arrive.
//
// This is the only way a ticket becomes admissible, and nothing automatic ever
// calls it. There is no webhook, no polling, no "mark as paid on request", and
// no code path anywhere in this tool that appends a payment-confirmed entry
// without a person filling in this form. A ticket that shows as paid when no
// money arrived is money the attraction never gets, so the confirmation names
// who confirmed it and what they were looking at.
func (r *Register) ConfirmPayment(c Confirmation) (*TicketState, error) {
	t := r.State().Tickets[c.TicketID]
	if t == nil {
		return nil, fmt.Errorf("there is no ticket %q on the register", clip(c.TicketID, 40))
	}
	if t.Voided {
		return nil, fmt.Errorf("ticket %s has been voided — confirming money against it would leave the ledger saying two different things. Issue a new ticket", t.ID)
	}
	if !c.Seen {
		return nil, errors.New("a payment is confirmed by a person who has seen the money arrive in the attraction's own bank or wallet app. Tick that box, or do not confirm it")
	}
	if strings.TrimSpace(c.ConfirmedBy) == "" {
		return nil, errors.New("say who is confirming this — a name or initials that mean something to you later")
	}
	if c.AmountMinor <= 0 {
		return nil, errors.New("confirm the amount that actually arrived, which is above zero")
	}
	if c.AmountMinor > MaxAmountMinor {
		return nil, fmt.Errorf("%s is above this tool's limit for one amount", Decimal(c.AmountMinor))
	}
	rail, err := ParseRail(c.Rail)
	if err != nil {
		return nil, err
	}
	occurred := c.OccurredOn
	if occurred.Zero() {
		occurred = Today()
	}

	e := newEntry(KindPaymentConfirmed)
	e.TicketID, e.SlotID = t.ID, t.SlotID
	e.AmountMinor, e.Currency = c.AmountMinor, t.Currency
	e.Method = string(rail)
	e.Reference = clip(strings.TrimSpace(c.Reference), MaxTextLen)
	e.ConfirmedBy = clip(strings.TrimSpace(c.ConfirmedBy), MaxTextLen)
	e.OccurredOn = occurred
	e.Note = clip(strings.TrimSpace(c.Note), MaxTextLen)
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Tickets[t.ID], nil
}

// ReversePayment records a refund as a NEW entry reversing a confirmed
// payment. It does not touch the entry it reverses, and both stay visible.
func (r *Register) ReversePayment(ticketID string, amountMinor int64, reason, by string, occurredOn Date) (*TicketState, error) {
	t := r.State().Tickets[ticketID]
	if t == nil {
		return nil, fmt.Errorf("there is no ticket %q on the register", clip(ticketID, 40))
	}
	if t.Confirmations == 0 {
		return nil, fmt.Errorf("no payment has ever been confirmed on ticket %s, so there is nothing to reverse", ticketID)
	}
	if amountMinor <= 0 {
		return nil, errors.New("a refund is above zero")
	}
	if amountMinor > t.NetConfirmedMinor() {
		return nil, fmt.Errorf("%s has been confirmed on ticket %s and %s has already been reversed, leaving %s — so %s cannot be refunded",
			Decimal(t.ConfirmedMinor), ticketID, Decimal(t.ReversedMinor), Decimal(t.NetConfirmedMinor()), Decimal(amountMinor))
	}
	if strings.TrimSpace(by) == "" {
		return nil, errors.New("say who is making this refund")
	}
	occurred := occurredOn
	if occurred.Zero() {
		occurred = Today()
	}
	e := newEntry(KindPaymentReversed)
	e.TicketID, e.SlotID = t.ID, t.SlotID
	e.AmountMinor, e.Currency = amountMinor, t.Currency
	e.ConfirmedBy = clip(strings.TrimSpace(by), MaxTextLen)
	e.Note = clip(strings.TrimSpace(reason), MaxTextLen)
	e.OccurredOn = occurred
	e.Supersedes = r.lastConfirmation(ticketID)
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Tickets[t.ID], nil
}

func (r *Register) lastConfirmation(ticketID string) int {
	for i := len(r.Entries) - 1; i >= 0; i-- {
		if r.Entries[i].TicketID == ticketID && r.Entries[i].Kind == KindPaymentConfirmed {
			return r.Entries[i].Seq
		}
	}
	return 0
}

// VoidTicket cancels a ticket and returns its places to the slot. The ticket
// stays in the register, marked, and any money confirmed on it stays recorded:
// refund it separately, so the money and the place are two visible acts.
func (r *Register) VoidTicket(ticketID, reason, by string) (*TicketState, error) {
	t := r.State().Tickets[ticketID]
	if t == nil {
		return nil, fmt.Errorf("there is no ticket %q on the register", clip(ticketID, 40))
	}
	if t.Voided {
		return nil, fmt.Errorf("ticket %s has already been voided", ticketID)
	}
	if t.Admitted {
		return nil, fmt.Errorf("ticket %s was admitted at the gate, so it cannot be voided — the visit happened. Refund it if you are refunding it", ticketID)
	}
	if strings.TrimSpace(reason) == "" {
		return nil, errors.New("say why this ticket is being voided — it is the only record of the reason")
	}
	e := newEntry(KindTicketVoided)
	e.TicketID, e.SlotID, e.Places = t.ID, t.SlotID, t.Places
	e.Note = clip(strings.TrimSpace(reason), MaxTextLen)
	e.ConfirmedBy = clip(strings.TrimSpace(by), MaxTextLen)
	e.Supersedes = t.IssuedSeq
	if _, err := r.append(e); err != nil {
		return nil, err
	}
	return r.State().Tickets[t.ID], nil
}

// ---------- the gate ----------

// ScanOutcome names, in one machine-readable word, why somebody did or did not
// get through. Every value other than ScanAdmitted is a refusal, and every
// refusal is both shown loudly and written to the ledger.
type ScanOutcome string

const (
	ScanAdmitted            ScanOutcome = "admitted"
	ScanUnreadable          ScanOutcome = "unreadable"
	ScanSignatureBad        ScanOutcome = "signature-does-not-match"
	ScanOtherKey            ScanOutcome = "signed-by-another-key"
	ScanNoKey               ScanOutcome = "no-key-to-check-against"
	ScanUnknownTicket       ScanOutcome = "not-in-this-register"
	ScanRegisterMismatch    ScanOutcome = "does-not-match-the-register"
	ScanVoided              ScanOutcome = "ticket-voided"
	ScanAlreadyAdmitted     ScanOutcome = "already-admitted"
	ScanPaymentNotConfirmed ScanOutcome = "payment-not-confirmed"
	ScanOutsideWindow       ScanOutcome = "outside-the-entry-window"
)

// ScanResult is the verdict at the gate: never a bare yes or no, always the
// reason and what to do about it.
type ScanResult struct {
	Outcome   ScanOutcome  `json:"outcome"`
	OK        bool         `json:"ok"`
	Headline  string       `json:"headline"`
	Detail    string       `json:"detail"`
	Action    string       `json:"action"`
	Ticket    *TicketState `json:"ticket"`
	Slot      *SlotState   `json:"slot"`
	Code      *TicketCode  `json:"code"`
	Window    string       `json:"window"`
	ScannedOn Date         `json:"scannedOn"`
	ScannedAt Clock        `json:"scannedAt"`
	EntrySeq  int          `json:"entrySeq"`
}

// Scan verifies a presented ticket code and, if everything holds, spends it.
//
// The order of the checks is the order in which the answers matter to the
// person on the gate. The signature is checked first and against the bytes
// that were PRESENTED, not against the stored record, so a data file that was
// edited to add a ticket cannot make that ticket verify.
//
// A ticket is spent by the admission entry. The second scan of the same ticket
// finds that entry and is refused, naming the time of the first.
func (r *Register) Scan(codeText string, public []byte, on Date, at Clock) (ScanResult, error) {
	out := ScanResult{ScannedOn: on, ScannedAt: at}
	if on.Zero() {
		out.ScannedOn = Today()
	}
	if !at.Set() {
		out.ScannedAt = NowClock()
	}

	code, err := ParseCode(codeText)
	if err != nil {
		out.Outcome = ScanUnreadable
		out.Headline = "REFUSED — this is not a ticket this gate can read."
		out.Detail = err.Error()
		out.Action = "Do not let them in on this. Look the visitor up by name in the register, or sell them a ticket."
		return r.recordRefusal(out, "")
	}
	out.Code = &code
	out.Window = fmt.Sprintf("%s, %s to %s", code.Date, code.Start, code.End)

	switch CheckSignature(code, public) {
	case SigAltered:
		out.Outcome = ScanSignatureBad
		out.Headline = "REFUSED — this ticket has been altered."
		out.Detail = "The code carries this attraction's key fingerprint, but the signature does not match what the code says. A field in it — the slot, the number of places or the amount — was changed after the ticket was issued."
		out.Action = "Keep the ticket if you can. Check the register for ticket " + code.TicketID + " and see what it should have said."
		return r.recordRefusal(out, code.TicketID)
	case SigOtherKey:
		out.Outcome = ScanOtherKey
		out.Headline = "REFUSED — this ticket was signed by a different key."
		out.Detail = fmt.Sprintf("It is signed by key %s, and this gate verifies against %s. That is what another attraction's ticket looks like, and it is also what this attraction's own tickets look like after the signing key has been replaced.", code.KeyFP, Fingerprint(public))
		out.Action = "If you have replaced the key file, tickets issued before the change cannot be verified here and must be checked by hand against the register."
		return r.recordRefusal(out, code.TicketID)
	case SigNoKey:
		out.Outcome = ScanNoKey
		out.Headline = "REFUSED — this gate has no key to check against."
		out.Detail = "No signing key is loaded, so no ticket can be verified. This is a fault in the setup, not a problem with the visitor's ticket."
		out.Action = "Stop and fix the key file before admitting anybody on a scan."
		return r.recordRefusal(out, code.TicketID)
	}

	state := r.State()
	ticket := state.Tickets[code.TicketID]
	if ticket == nil {
		out.Outcome = ScanUnknownTicket
		out.Headline = "REFUSED — this ticket is not in this register."
		out.Detail = fmt.Sprintf("The signature is this attraction's own, but there is no ticket %s here. Either this register is not the one the ticket was sold from, or it has been restored from a backup made before the sale.", code.TicketID)
		out.Action = "Do not admit on the signature alone. A ticket with no record here has no payment record and no spend record, so it cannot be told from one already used."
		return r.recordRefusal(out, code.TicketID)
	}
	out.Ticket = ticket
	out.Slot = state.Slots[ticket.SlotID]

	if ticket.SlotID != code.SlotID || ticket.Places != code.Places || ticket.DueMinor != code.AmountMinor {
		out.Outcome = ScanRegisterMismatch
		out.Headline = "REFUSED — the ticket and the register disagree."
		out.Detail = fmt.Sprintf("The signed ticket says slot %s, %d place(s), %s. The register says slot %s, %d place(s), %s. The signature is valid, so the ticket is the original — which means the data file has been changed.",
			code.SlotID, code.Places, Decimal(code.AmountMinor), ticket.SlotID, ticket.Places, Decimal(ticket.DueMinor))
		out.Action = "Run the ledger check in the Ledger tab. Do not admit until you know which is right."
		return r.recordRefusal(out, code.TicketID)
	}

	if ticket.Voided {
		out.Outcome = ScanVoided
		out.Headline = "REFUSED — this ticket was cancelled."
		out.Detail = "Ticket " + ticket.ID + " was voided and its place given back to the slot. Reason recorded: " + orDash(ticket.VoidReason)
		out.Action = "If this is a mistake, sell a new ticket — a voided ticket is never un-voided."
		return r.recordRefusal(out, code.TicketID)
	}

	if ticket.Admitted {
		out.Outcome = ScanAlreadyAdmitted
		out.Headline = "REFUSED — this ticket has already been used."
		out.Detail = fmt.Sprintf("Ticket %s was admitted at %s (recorded %s). A ticket admits its party once.", ticket.ID, ticket.AdmittedClock, ticket.AdmittedAt)
		out.Action = "A second scan of the same ticket is what a photographed or forwarded ticket looks like. Sell a new ticket if they want to come in again."
		return r.recordRefusal(out, code.TicketID)
	}

	if !ticket.PaymentConfirmed() {
		out.Outcome = ScanPaymentNotConfirmed
		out.Headline = "REFUSED — nobody has confirmed that this was paid for."
		out.Detail = fmt.Sprintf("Ticket %s is for %s and %s has been confirmed as received, leaving %s outstanding. A payment request is not a payment: this tool cannot see money arriving, so a person has to confirm it.",
			ticket.ID, Format(ticket.DueMinor, r.Attraction.Market), Format(ticket.NetConfirmedMinor(), r.Attraction.Market), Format(ticket.OutstandingMinor(), r.Attraction.Market))
		out.Action = "Take the money now, confirm it on the Tickets tab, then scan again."
		return r.recordRefusal(out, code.TicketID)
	}

	from, to := int(code.Start)-r.Attraction.GraceBefore, int(code.End)+r.Attraction.GraceAfter
	if c := out.ScannedOn.Compare(code.Date); c != 0 {
		out.Outcome = ScanOutsideWindow
		out.Headline = "REFUSED — this ticket is for a different day."
		out.Detail = fmt.Sprintf("The ticket is for %s. Today is %s.", code.Date, out.ScannedOn)
		out.Action = "Tickets are for a timed slot on a named day. Decide yourself whether to honour it; the tool will not do it quietly."
		return r.recordRefusal(out, code.TicketID)
	}
	if int(out.ScannedAt) < from || int(out.ScannedAt) > to {
		out.Outcome = ScanOutsideWindow
		out.Headline = "REFUSED — this is outside the ticket's entry window."
		out.Detail = fmt.Sprintf("The ticket admits between %s and %s, widened by your own grace of %d minutes before and %d after, so %s to %s. It is %s.",
			code.Start, code.End, r.Attraction.GraceBefore, r.Attraction.GraceAfter, Clock(from), Clock(to), out.ScannedAt)
		out.Action = "Decide yourself whether to honour it. If your gate is more forgiving than this, change the grace in Settings rather than ignoring the refusal."
		return r.recordRefusal(out, code.TicketID)
	}

	e := newEntry(KindAdmitted)
	e.TicketID, e.SlotID = ticket.ID, ticket.SlotID
	e.Date, e.Start, e.End = code.Date, code.Start, code.End
	e.Places, e.ScanAt, e.OccurredOn = ticket.Places, out.ScannedAt, out.ScannedOn
	e.Outcome = string(ScanAdmitted)
	saved, err := r.append(e)
	if err != nil {
		return out, err
	}
	after := r.State()
	out.Outcome, out.OK, out.EntrySeq = ScanAdmitted, true, saved.Seq
	out.Ticket, out.Slot = after.Tickets[ticket.ID], after.Slots[ticket.SlotID]
	out.Headline = fmt.Sprintf("ADMIT %d — ticket %s, %s slot.", ticket.Places, ticket.ID, code.Start)
	out.Detail = "Signature verified against this attraction's key, payment confirmed, inside the entry window. This ticket is now spent: scanning it again will be refused."
	out.Action = "Let them in."
	return out, nil
}

// recordRefusal writes the refusal to the ledger and returns the result. A
// refused scan is as much a fact about the day as an admission, and a gate
// that quietly discards them leaves nothing to look at when the takings and
// the head count disagree.
func (r *Register) recordRefusal(out ScanResult, ticketID string) (ScanResult, error) {
	e := newEntry(KindAdmissionRefused)
	e.TicketID = ticketID
	e.Outcome = string(out.Outcome)
	e.Note = clip(out.Headline, MaxTextLen)
	e.ScanAt, e.OccurredOn = out.ScannedAt, out.ScannedOn
	if out.Ticket != nil {
		e.SlotID, e.Places = out.Ticket.SlotID, out.Ticket.Places
	}
	saved, err := r.append(e)
	if err != nil {
		return out, err
	}
	out.EntrySeq = saved.Seq
	return out, nil
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
