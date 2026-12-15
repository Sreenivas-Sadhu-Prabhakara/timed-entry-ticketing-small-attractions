package tickets

import (
	"fmt"
	"strings"
	"testing"
)

func TestUPIIntent(t *testing.T) {
	link, err := UPIIntent("cave.trust@okicici", "Hill Cave Trust", 45000, "Ticket T-0001")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"upi://pay?pa=cave.trust@okicici",
		"&pn=Hill%20Cave%20Trust",
		"&am=450.00",
		"&cu=INR",
		"&tn=Ticket%20T-0001",
	} {
		if !strings.Contains(link, want) {
			t.Errorf("link %q is missing %q", link, want)
		}
	}
	// A merchant transaction reference is deliberately absent.
	if strings.Contains(link, "&tr=") || strings.Contains(link, "&mc=") {
		t.Error("a merchant reference must not be sent for an ordinary VPA")
	}
}

func TestUPIIntentRefusesNonsense(t *testing.T) {
	for _, vpa := range []string{"", "nobody", "@bank", "a@", "has space@bank", "x@1"} {
		if _, err := UPIIntent(vpa, "X", 100, ""); err == nil {
			t.Errorf("%q was accepted as a UPI address", vpa)
		}
	}
	if _, err := UPIIntent("a.b@okbank", "X", 0, ""); err == nil {
		t.Error("a zero-amount UPI request was built")
	}
}

// A QR Ph payload built here must check out under the standard's own CRC, so
// an app that validates the checksum accepts it.
func TestCRC16MatchesTheEMVWorkedExample(t *testing.T) {
	// The EMVCo Merchant-Presented Mode specification's worked example: the
	// payload below, with its CRC in field 63, is published with the value
	// A13A.
	const payload = "00020101021229300012D156000000000510A93FO3230Q31280012D15600000001030812345678520441115802CN5914BEST TRANSPORT6007BEIJING64200002ZH0104最佳运输0202北京540523.7253031565502016233030412340603***0708A60086670902ME91320016A0112233449988770708123456786304"
	if got := fmt.Sprintf("%04X", CRC16(payload)); got != "A13A" {
		t.Fatalf("CRC = %s, want A13A", got)
	}
}

// buildStaticQRPh assembles a minimal valid static QR Ph payload the way a
// bank's app would, so the tests exercise the real shape rather than a stub.
func buildStaticQRPh(merchant, city string) string {
	fields := []string{
		"00" + "02" + "01", // payload format indicator
		"01" + "02" + "11", // point of initiation: static
		fmt.Sprintf("26%02d%s", len("0011ph.ppmi.p2m"), "0011ph.ppmi.p2m"),
		"52" + "04" + "0000",
		"53" + "03" + "608", // PHP
		"58" + "02" + "PH",
		fmt.Sprintf("59%02d%s", len(merchant), merchant),
		fmt.Sprintf("60%02d%s", len(city), city),
	}
	body := strings.Join(fields, "") + "6304"
	return body + fmt.Sprintf("%04X", CRC16(body))
}

func TestCheckQRPh(t *testing.T) {
	good := buildStaticQRPh("BANAUE VIEWPOINT", "BANAUE")
	info, err := CheckQRPh(good)
	if err != nil {
		t.Fatalf("a well-formed static code was rejected: %v", err)
	}
	if info.MerchantName != "BANAUE VIEWPOINT" || info.City != "BANAUE" {
		t.Fatalf("read back %+v", info)
	}
	if info.Dynamic || info.HasAmount {
		t.Fatal("a static code carries no amount")
	}
}

// Every way a pasted code can be wrong is an error that says where, not a
// payload read as far as it would go.
func TestCheckQRPhRefusesBadInput(t *testing.T) {
	good := buildStaticQRPh("BANAUE VIEWPOINT", "BANAUE")
	cases := map[string]string{
		"empty":           "",
		"not an EMV code": "https://example.test/pay",
		"truncated":       good[:len(good)-8],
		"bad CRC":         good[:len(good)-4] + "0000",
		"a ticket code":   TicketCanonicalVersion + "|T-0001",
	}
	for name, payload := range cases {
		if _, err := CheckQRPh(payload); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	// A code that already has an amount in it is refused with the reason: it
	// is a one-payment code, not the attraction's own static one.
	dynamic, err := QRPhWithAmount(good, 15000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CheckQRPh(dynamic); err == nil || !strings.Contains(err.Error(), "already has an amount") {
		t.Fatalf("a dynamic code should be refused with a reason, got %v", err)
	}
}

func TestQRPhWithAmountReissuesCorrectly(t *testing.T) {
	good := buildStaticQRPh("BANAUE VIEWPOINT", "BANAUE")
	out, err := QRPhWithAmount(good, 45050)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := ParseEMV(out)
	if err != nil {
		t.Fatalf("the re-issued payload does not parse: %v", err)
	}
	seen := map[string]string{}
	for _, f := range fields {
		seen[f.ID] = f.Value
	}
	if seen["54"] != "450.50" {
		t.Fatalf("amount field = %q, want 450.50", seen["54"])
	}
	if seen["01"] != "12" {
		t.Fatalf("point of initiation = %q, want 12 (dynamic)", seen["01"])
	}
	if seen["59"] != "BANAUE VIEWPOINT" {
		t.Fatal("the merchant name was lost in re-issuing")
	}
	// Fields in ascending ID order, as the specification requires.
	for i := 1; i < len(fields); i++ {
		if fields[i-1].ID > fields[i].ID {
			t.Fatalf("field %s came after %s", fields[i].ID, fields[i-1].ID)
		}
	}
	if _, err := QRPhWithAmount(good, 0); err == nil {
		t.Error("a zero-amount QR Ph code was built")
	}
}

func TestWalletNumber(t *testing.T) {
	for _, raw := range []string{"09171234567", "+639171234567", "0917 123 4567", "63 917 123 4567"} {
		got, err := WalletNumber(raw)
		if err != nil {
			t.Errorf("%q: %v", raw, err)
			continue
		}
		if got != "0917 123 4567" {
			t.Errorf("%q became %q", raw, got)
		}
	}
	for _, raw := range []string{"", "12345", "0817123456", "081712345678", "08171234567"} {
		if _, err := WalletNumber(raw); err == nil {
			t.Errorf("%q was accepted as a Philippine mobile number", raw)
		}
	}
}

// Every payment request carries the standing warning, and a rail with no
// account behind it is an error at the counter rather than a blank code.
func TestBuildPaymentRequest(t *testing.T) {
	in := Payee{Name: "Hill Cave Trust", Market: India, UPIVPA: "cave@okicici"}
	upi, err := BuildPaymentRequest(in, RailUPI, 15000, "Ticket T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if upi.Payload == "" || upi.Link == "" {
		t.Fatal("a UPI request should carry both a link and a QR payload")
	}
	if !strings.Contains(upi.Warning, "does not take or check payments") {
		t.Fatalf("warning = %q", upi.Warning)
	}
	if !strings.Contains(upi.Instruction, "₹150") {
		t.Fatalf("the instruction should name the amount, got %q", upi.Instruction)
	}

	cash, err := BuildPaymentRequest(in, RailCash, 15000, "")
	if err != nil {
		t.Fatal(err)
	}
	if cash.Payload != "" || cash.Link != "" {
		t.Fatal("cash has nothing to scan")
	}

	if _, err := BuildPaymentRequest(Payee{Market: India}, RailUPI, 15000, ""); err == nil {
		t.Fatal("a UPI request with no address behind it should fail at the counter")
	}
	if _, err := BuildPaymentRequest(Payee{Market: Philippines}, RailQRPh, 15000, ""); err == nil {
		t.Fatal("a QR Ph request with no code behind it should fail at the counter")
	}
	if _, err := BuildPaymentRequest(Payee{Market: Philippines}, RailGCash, 15000, ""); err == nil {
		t.Fatal("a GCash request with no number behind it should fail at the counter")
	}
}

func TestParseRailRejectsAnythingElse(t *testing.T) {
	for _, good := range []string{"cash", "UPI", " qrph ", "gcash", "other"} {
		if _, err := ParseRail(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	// Trap 12 again: an option that posts its own label must not be believed.
	for _, bad := range []string{"", "Cash at the counter", "paypal", "— how are they paying? —"} {
		if _, err := ParseRail(bad); err == nil {
			t.Errorf("%q was accepted as a payment method", bad)
		}
	}
}
