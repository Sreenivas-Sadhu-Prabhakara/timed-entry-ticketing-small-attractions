package tickets

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"
)

func sampleCode() TicketCode {
	return TicketCode{
		TicketID: "T-0001", SlotID: "2026-12-20T10:00",
		Date: NewDate(2026, time.December, 20), Start: 600, End: 630,
		Places: 3, AmountMinor: 45000, Currency: "INR",
	}
}

func TestSignAndVerify(t *testing.T) {
	key, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signed := sampleCode().Sign(key)
	if signed.KeyFP != key.Fingerprint() {
		t.Fatal("a signed ticket carries the signing key's fingerprint")
	}
	if got := CheckSignature(signed, key.Public()); got != SigValid {
		t.Fatalf("a freshly signed ticket should verify, got %s", got)
	}
	// And it survives the round trip through the QR text.
	parsed, err := ParseCode(signed.Text())
	if err != nil {
		t.Fatal(err)
	}
	if got := CheckSignature(parsed, key.Public()); got != SigValid {
		t.Fatalf("after a round trip through the code text: %s", got)
	}
}

// Ed25519 signing is deterministic, which is why a reprint is the same ticket
// rather than a second one.
func TestReprintIsTheSameTicket(t *testing.T) {
	key, _ := NewKeyPair()
	a := sampleCode().Sign(key)
	b := sampleCode().Sign(key)
	if a.Text() != b.Text() {
		t.Fatal("signing the same ticket twice produced two different codes")
	}
}

// Every field the signature covers, changed one at a time, must break it.
func TestEveryCoveredFieldIsCovered(t *testing.T) {
	key, _ := NewKeyPair()
	signed := sampleCode().Sign(key)

	mutations := map[string]func(c *TicketCode){
		"ticket number": func(c *TicketCode) { c.TicketID = "T-0002" },
		"slot":          func(c *TicketCode) { c.SlotID = "2026-12-20T11:00" },
		"date":          func(c *TicketCode) { c.Date = NewDate(2026, time.December, 21) },
		"start":         func(c *TicketCode) { c.Start = 660 },
		"end":           func(c *TicketCode) { c.End = 1200 },
		"places":        func(c *TicketCode) { c.Places = 30 },
		"amount":        func(c *TicketCode) { c.AmountMinor = 1 },
		"currency":      func(c *TicketCode) { c.Currency = "PHP" },
	}
	for name, mutate := range mutations {
		tampered := signed
		mutate(&tampered)
		if got := CheckSignature(tampered, key.Public()); got != SigAltered {
			t.Errorf("changing the %s gave %s, want %s — that field is not covered by the signature", name, got, SigAltered)
		}
	}
}

func TestSignatureFromAnotherKeyIsNamedAsSuch(t *testing.T) {
	ours, _ := NewKeyPair()
	theirs, _ := NewKeyPair()
	signed := sampleCode().Sign(theirs)
	if got := CheckSignature(signed, ours.Public()); got != SigOtherKey {
		t.Fatalf("got %s, want %s — a ticket from another attraction must not be confused with a tampered one", got, SigOtherKey)
	}
	// It still verifies under its own key: it is a real ticket, from elsewhere.
	if got := CheckSignature(signed, theirs.Public()); got != SigValid {
		t.Fatalf("got %s under its own key", got)
	}
}

func TestNoKeyIsNotTreatedAsAFailedCheck(t *testing.T) {
	key, _ := NewKeyPair()
	signed := sampleCode().Sign(key)
	if got := CheckSignature(signed, ed25519.PublicKey(nil)); got != SigNoKey {
		t.Fatalf("got %s, want %s — an unconfigured gate must not read as a bad ticket", got, SigNoKey)
	}
}

// A scan of some other QR entirely must be refused as unreadable, naming why,
// never half-parsed into something that looks like a ticket.
func TestParseCodeRefusesAnythingElse(t *testing.T) {
	key, _ := NewKeyPair()
	good := sampleCode().Sign(key).Text()

	cases := map[string]string{
		"empty":                "",
		"a URL":                "https://example.test/ticket/1",
		"a UPI link":           "upi://pay?pa=cave@okbank&am=150.00&cu=INR",
		"an EMV payload":       "000201010211...6304ABCD",
		"right tag, too short": TicketCanonicalVersion + "|T-0001|2026-12-20T10:00",
		"bad ticket number":    strings.Replace(good, "T-0001", "TICKET1", 1),
		"bad currency":         strings.Replace(good, "INR", "USD", 1),
	}
	for name, text := range cases {
		if _, err := ParseCode(text); err == nil {
			t.Errorf("%s was accepted as a ticket code", name)
		}
	}

	// A truncated signature is refused by shape before any cryptography runs.
	if _, err := ParseCode(good[:len(good)-2]); err == nil {
		t.Error("a signature of the wrong length was accepted")
	}
}

func TestParseCodeErrorsSayWhatIsWrong(t *testing.T) {
	_, err := ParseCode("https://example.test/t/1")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), TicketCanonicalVersion) {
		t.Fatalf("the error should say what a ticket code looks like, got %q", err)
	}
}

// The holder's name is deliberately absent from the signed payload and the QR.
func TestHolderNameIsNotInTheCode(t *testing.T) {
	key, _ := NewKeyPair()
	signed := sampleCode().Sign(key)
	for _, text := range []string{string(signed.Canonical()), signed.Text()} {
		if strings.Contains(strings.ToLower(text), "holder") {
			t.Fatal("the ticket code must not carry the holder")
		}
	}
}

func TestFingerprintIsStableAndShaped(t *testing.T) {
	key, _ := NewKeyPair()
	fp := key.Fingerprint()
	if fp != Fingerprint(key.Public()) {
		t.Fatal("the fingerprint should not depend on who asks")
	}
	if !fpPattern.MatchString(fp) {
		t.Fatalf("fingerprint %q is not in the published shape", fp)
	}
	if Fingerprint(nil) != "" {
		t.Fatal("no key, no fingerprint")
	}
}

func TestPublicKeyExportsAsPEM(t *testing.T) {
	key, _ := NewKeyPair()
	pem, err := key.PEM()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pem, "-----BEGIN PUBLIC KEY-----") {
		t.Fatalf("not a PEM public key: %.40s", pem)
	}
}

func TestKeyPairRebuildsFromItsSeed(t *testing.T) {
	key, _ := NewKeyPair()
	same, err := KeyPairFromSeed(key.Seed())
	if err != nil {
		t.Fatal(err)
	}
	if same.Fingerprint() != key.Fingerprint() {
		t.Fatal("a key rebuilt from its seed should be the same key")
	}
	if _, err := KeyPairFromSeed([]byte("too short")); err == nil {
		t.Fatal("a seed of the wrong length should be refused")
	}
}
