package tickets

// Every figure this tool uses lives in this file. There is exactly one figure
// here that affects whether somebody gets through the gate — the entry-window
// grace — and it is this tool's own convention, editable in Settings, shown in
// the interface as the operator's own setting rather than as a rule.
//
// WHAT IS DELIBERATELY NOT HERE
//
// No ticket price. No discount rate. No payment fee. No transaction limit. No
// settlement time. None of these is this tool's to assert:
//
//   - Ticket prices are the attraction's own, set in Settings as named tariffs.
//     An entrance fee at a community-run cave or a heritage home is fixed by
//     whoever runs it, sometimes by a local resolution; there is no national
//     figure and this tool ships none.
//
//   - A statutory discount — for instance the Philippine senior citizen and
//     person-with-disability discounts, which exist under their own Acts — is
//     NOT implemented. Create a tariff for it and set the rate yourself. The
//     tool asserts no percentage, no eligibility test and no VAT treatment,
//     because getting any of those wrong at a ticket counter is worse than not
//     offering them. If you add a percentage, read the rounding note at the
//     top of money.go: you will have introduced a rounding decision this tool
//     currently does not have.
//
//   - UPI and QR Ph transaction limits, charges and settlement times are set
//     by your own bank or e-money issuer and by the rails' own rules, and they
//     change. This tool reads none of them and asserts none of them. It builds
//     a payment link or code locally and stops there.

// ---------- the entry window ----------

// GraceBeforeDefault and GraceAfterDefault widen the window a timed-entry
// ticket is accepted in, in minutes either side of the slot. A visitor who
// arrives five minutes early should not be turned away, and a queue at 10:00
// is still the 10:00 queue at 10:12.
//
// These are this tool's own convention and nothing else — no authority
// publishes an entry-window grace for a museum. Set them to whatever your gate
// actually does. Setting both to zero makes the window exactly the slot.
const (
	GraceBeforeDefault = 10
	GraceAfterDefault  = 15
)

// MaxGraceMinutes caps the grace at twelve hours, which is already longer than
// any attraction's opening day, so a mistyped figure cannot quietly turn a
// timed ticket into an any-time ticket.
const MaxGraceMinutes = 720

// ---------- sanity caps ----------

const (
	// MaxCapacity caps the places in one slot. A small attraction with a
	// capacity above this is not the kind of place this tool is for, and the
	// cap stops a typed-in capacity of 1000000 from reading as "unlimited".
	MaxCapacity = 5000

	// MaxPlacesPerTicket caps one booking. A coach party is a real thing, a
	// party of nine hundred is a typo.
	MaxPlacesPerTicket = 200

	// MaxSlots caps the slot list, which is a few dozen a day.
	MaxSlots = 5000

	// MaxTariffs caps the named rates. Adult, child, student, senior,
	// resident, free — a handful, not a catalogue.
	MaxTariffs = 40

	// MaxEntries caps the append-only ledger. A busy day at a small
	// attraction is a few hundred entries, so this holds years.
	MaxEntries = 500_000

	// MaxTextLen caps every free-text field, so a pasted document cannot
	// bloat the data file.
	MaxTextLen = 300

	// MaxPayloadLen caps a pasted QR Ph payload. The standard's payloads are
	// a few hundred characters.
	MaxPayloadLen = 1000
)

// ---------- what the tool calls itself in signed and hashed bytes ----------
//
// Both of these are VERSION TAGS and they matter. The canonical byte form that
// a signature or a hash is taken over must carry the version it was produced
// under, or adding a field to a struct later makes every ticket already issued
// fail to verify and every ledger entry already written read as broken.
//
// When a field is added to either canonical form, bump the tag on the new form
// and keep producing the old bytes for records that carry the old tag. Never
// re-tag an existing record.

const (
	// TicketCanonicalVersion tags the bytes a ticket's Ed25519 signature is
	// taken over. It is also the first field of the QR text, so a scanner
	// reading some other tool's QR is told it is not a ticket from here
	// rather than being half-parsed.
	TicketCanonicalVersion = "OMSME-TET1"

	// EntryCanonicalVersion tags the bytes a ledger entry's SHA-256 hash is
	// taken over.
	EntryCanonicalVersion = "omsme-timed-entry-ledger-entry/1"
)
