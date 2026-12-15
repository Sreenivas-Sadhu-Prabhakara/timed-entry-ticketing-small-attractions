package tickets

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// THIS TOOL DOES NOT TAKE PAYMENTS.
//
// It builds a payment request — a UPI deep link, a QR Ph payload re-issued for
// the amount, or the wallet number to send to — out of figures already on the
// machine. Building one is pure string work: no bank, no wallet, no payment
// gateway and no network of any kind is involved, and this tool makes no
// outbound connection ever.
//
// The visitor pays the attraction directly, from their own app into the
// attraction's own account. The money never passes through this tool, and this
// tool has no way to see whether it arrived. That is why "payment requested"
// and "payment confirmed by the operator" are two different states in the
// ledger, and why only a person looking at their own bank or wallet app can
// move a ticket from the first to the second.
//
// WHAT THIS FILE ASSERTS ABOUT THE RAILS. Only the shape of the link or code:
//
//   - UPI: the upi://pay deep link with the parameters pa (payee address), pn
//     (payee name), am (amount), cu (currency) and tn (a note), per NPCI's UPI
//     deep-linking specification. No tr or mc parameter is sent: those identify
//     a registered merchant, and some apps refuse a link carrying them for an
//     ordinary bank VPA.
//
//   - QR Ph, the Philippines' national QR code standard, is built on the EMVCo
//     Merchant-Presented Mode specification: two digits of field ID, two digits
//     of length, then the value, closed by a CRC in field 63. The operator's
//     own bank or e-money issuer gives them a static QR Ph code; this tool
//     re-issues it with an amount in field 54 and recomputes the CRC.
//
// It asserts NO limit, NO fee, NO settlement time and NO eligibility rule for
// either rail. Those are set by your own bank or e-money issuer — GCash and
// Maya are issuers regulated by the Bangko Sentral ng Pilipinas, your UPI
// handle is issued by your own bank or PSP — and they change. Whether a
// particular bank's app honours an amount added to a static QR Ph code is up to
// that bank: test it with your own account and a one-peso ticket before you
// rely on it at a gate.

// Rail is how the operator asked to be paid for a ticket.
type Rail string

const (
	// RailCash is money in the hand at the counter. There is no link to build.
	RailCash Rail = "cash"
	// RailUPI is an Indian UPI deep link or QR.
	RailUPI Rail = "upi"
	// RailQRPh is a Philippine QR Ph code re-issued for the amount.
	RailQRPh Rail = "qrph"
	// RailGCash is a send-to-number instruction for GCash or Maya.
	RailGCash Rail = "gcash"
	// RailOther is anything else the operator settles themselves — a bank
	// transfer, a card machine that is not this tool's business.
	RailOther Rail = "other"
)

// ParseRail validates a rail arriving from a form rather than trusting it.
func ParseRail(s string) (Rail, error) {
	switch Rail(strings.ToLower(strings.TrimSpace(s))) {
	case RailCash:
		return RailCash, nil
	case RailUPI:
		return RailUPI, nil
	case RailQRPh:
		return RailQRPh, nil
	case RailGCash:
		return RailGCash, nil
	case RailOther:
		return RailOther, nil
	}
	return "", fmt.Errorf("%q is not a payment method: use cash, upi, qrph, gcash or other", s)
}

// Label is how a rail is named on screen and in the ledger.
func (r Rail) Label() string {
	switch r {
	case RailCash:
		return "Cash at the counter"
	case RailUPI:
		return "UPI"
	case RailQRPh:
		return "QR Ph"
	case RailGCash:
		return "GCash or Maya, to a mobile number"
	case RailOther:
		return "Other, settled outside this tool"
	}
	return string(r)
}

// PaymentRequest is what the counter shows the visitor. It is a request and
// the wording says so everywhere it appears.
type PaymentRequest struct {
	Rail        Rail   `json:"rail"`
	RailLabel   string `json:"railLabel"`
	AmountMinor int64  `json:"amountMinor"`
	Amount      string `json:"amount"`
	Currency    string `json:"currency"`
	// Payload is the text to put in a QR, empty for a rail that has none.
	Payload string `json:"payload"`
	// Link is a tappable deep link, empty for a rail that has none.
	Link string `json:"link"`
	// Instruction is what to say to the visitor, in words.
	Instruction string `json:"instruction"`
	// Warning is the standing truth about every rail here.
	Warning string `json:"warning"`
}

// ---------- UPI (India) ----------

// vpaPattern is the shape of a UPI virtual payment address: a handle, an @,
// and the PSP's suffix. It is a check for typos, not a lookup — whether the
// address exists is something only the payer's UPI app can tell.
var vpaPattern = regexp.MustCompile(`^[a-zA-Z0-9.\-_]{2,256}@[a-zA-Z][a-zA-Z0-9.\-]{1,63}$`)

// ValidVPA reports whether vpa looks like a UPI address.
func ValidVPA(vpa string) bool { return vpaPattern.MatchString(vpa) }

// UPIIntent builds a upi://pay link. Tapping it on a phone offers every
// installed UPI app with the amount already filled in; the same text in a QR
// works from any UPI app's scanner.
func UPIIntent(vpa, payee string, amountMinor int64, note string) (string, error) {
	if !ValidVPA(vpa) {
		return "", fmt.Errorf("%q is not a UPI address (it should look like name@bank)", vpa)
	}
	if amountMinor <= 0 {
		return "", errors.New("a UPI request needs an amount above zero")
	}
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	// The address goes in verbatim. ValidVPA has already restricted it to
	// letters, digits, dot, hyphen, underscore and one @, none of which needs
	// escaping — and NPCI's own examples show pa=name@bank unescaped, which
	// is what the apps are tested against. Percent-encoding the @ is legal
	// and some apps still mishandle it.
	link := "upi://pay?pa=" + vpa
	if p := strings.TrimSpace(payee); p != "" {
		link += "&pn=" + esc(clip(p, 50))
	}
	link += "&am=" + Decimal(amountMinor) + "&cu=INR"
	if n := strings.TrimSpace(note); n != "" {
		link += "&tn=" + esc(clip(n, 50))
	}
	return link, nil
}

// ---------- QR Ph (Philippines) ----------

// TLV is one top-level field of an EMV QR payload.
type TLV struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// ParseEMV splits a payload into its top-level fields and checks the CRC. A
// payload that does not check out is an error naming where it went wrong, not
// a payload read as far as it would go.
func ParseEMV(payload string) ([]TLV, error) {
	payload = strings.TrimSpace(payload)
	if len(payload) > MaxPayloadLen {
		return nil, fmt.Errorf("that payload is %d characters, longer than any QR Ph code", len(payload))
	}
	if !strings.HasPrefix(payload, "000201") {
		return nil, errors.New("this is not an EMV QR payload: it should start with 000201")
	}
	var fields []TLV
	for i := 0; i < len(payload); {
		if i+4 > len(payload) {
			return nil, fmt.Errorf("the payload ends mid-field at character %d", i)
		}
		id := payload[i : i+2]
		n, err := strconv.Atoi(payload[i+2 : i+4])
		if err != nil || !isDigits(id) {
			return nil, fmt.Errorf("bad field header %q at character %d", payload[i:i+4], i)
		}
		if i+4+n > len(payload) {
			return nil, fmt.Errorf("field %s says it is %d long but the payload ends first", id, n)
		}
		fields = append(fields, TLV{ID: id, Value: payload[i+4 : i+4+n]})
		i += 4 + n
	}
	last := fields[len(fields)-1]
	if last.ID != "63" || len(last.Value) != 4 {
		return nil, errors.New("the payload has no CRC (field 63) at the end — it may have been cut short")
	}
	want := fmt.Sprintf("%04X", CRC16(payload[:len(payload)-4]))
	if !strings.EqualFold(last.Value, want) {
		return nil, fmt.Errorf("the CRC is %s but the content gives %s — the text was changed or mistyped", last.Value, want)
	}
	return fields, nil
}

// QRPhInfo is what Settings shows back after reading a pasted code, so the
// operator can see it is the account they meant.
type QRPhInfo struct {
	MerchantName string `json:"merchantName"`
	City         string `json:"city"`
	Currency     string `json:"currency"`
	Country      string `json:"country"`
	Dynamic      bool   `json:"dynamic"`
	HasAmount    bool   `json:"hasAmount"`
}

// CheckQRPh validates a pasted static QR Ph payload: correct CRC, currency 608
// (peso), country PH, and no amount already fixed in it.
func CheckQRPh(payload string) (QRPhInfo, error) {
	fields, err := ParseEMV(payload)
	if err != nil {
		return QRPhInfo{}, err
	}
	var info QRPhInfo
	for _, f := range fields {
		switch f.ID {
		case "01":
			info.Dynamic = f.Value == "12"
		case "53":
			info.Currency = f.Value
		case "54":
			info.HasAmount = true
		case "58":
			info.Country = f.Value
		case "59":
			info.MerchantName = f.Value
		case "60":
			info.City = f.Value
		}
	}
	if info.Currency != "608" {
		return info, fmt.Errorf("the code's currency is %q, not 608 (Philippine peso)", info.Currency)
	}
	if info.Country != "PH" {
		return info, fmt.Errorf("the code's country is %q, not PH", info.Country)
	}
	if info.HasAmount {
		return info, errors.New("this code already has an amount fixed in it — paste your attraction's static code, not one generated for a single payment")
	}
	return info, nil
}

// QRPhWithAmount returns the static payload re-issued with the amount in field
// 54 and the point-of-initiation field 01 set to 12 (dynamic, one payment),
// with the CRC recomputed. Fields are written in ascending ID order.
func QRPhWithAmount(payload string, amountMinor int64) (string, error) {
	if amountMinor <= 0 {
		return "", errors.New("an amount above zero is required")
	}
	fields, err := ParseEMV(payload)
	if err != nil {
		return "", err
	}
	kept := make([]TLV, 0, len(fields)+1)
	for _, f := range fields {
		switch f.ID {
		case "54", "63":
			continue
		case "01":
			f.Value = "12"
		}
		kept = append(kept, f)
	}
	kept = append(kept, TLV{ID: "54", Value: Decimal(amountMinor)})
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	var b strings.Builder
	for _, f := range kept {
		fmt.Fprintf(&b, "%s%02d%s", f.ID, len(f.Value), f.Value)
	}
	b.WriteString("6304")
	return b.String() + fmt.Sprintf("%04X", CRC16(b.String())), nil
}

// CRC16 is CRC-16/CCITT-FALSE (polynomial 0x1021, initial 0xFFFF), the
// checksum an EMV QR payload carries in field 63.
func CRC16(s string) uint16 {
	crc := uint16(0xFFFF)
	for i := 0; i < len(s); i++ {
		crc ^= uint16(s[i]) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// ---------- GCash and Maya (Philippines) ----------

var phDigits = regexp.MustCompile(`[^0-9]`)

// WalletNumber renders a Philippine mobile number the way it is typed into
// "Send money": 0917 123 4567. GCash and Maya both send to a mobile number,
// which is the payment line when the attraction has no QR Ph code.
func WalletNumber(raw string) (string, error) {
	digits := phDigits.ReplaceAllString(raw, "")
	digits = strings.TrimPrefix(digits, "63")
	digits = strings.TrimPrefix(digits, "0")
	if len(digits) != 10 || digits[0] != '9' {
		return "", fmt.Errorf("%q is not a Philippine mobile number (it should look like 0917 123 4567)", raw)
	}
	local := "0" + digits
	return local[:4] + " " + local[4:7] + " " + local[7:], nil
}

// ---------- building the request ----------

// Payee is the attraction's own payment details, as typed into Settings.
type Payee struct {
	Name        string `json:"name"`
	Market      Market `json:"market"`
	UPIVPA      string `json:"upiVpa"`
	QRPhPayload string `json:"qrPhPayload"`
	WalletNo    string `json:"walletNumber"`
}

// standingWarning is shown with every payment request this tool produces, on
// screen and in the printed ticket. It is not decoration: it is the difference
// between a ticket that was paid for and one that was not.
const standingWarning = "This tool does not take or check payments. It has produced a request only. " +
	"The ticket stays UNPAID until somebody looks at the attraction's own bank or wallet app, sees the money, " +
	"and confirms it here by hand."

// PaymentWarning is that standing truth, for the interface and the docs to
// show in the same words the code uses.
func PaymentWarning() string { return standingWarning }

// BuildPaymentRequest produces the link or code for a rail, or an error that
// says what is missing. It never returns a half-built request: a rail with no
// account details behind it is an error at the counter, not a blank QR the
// visitor is left staring at.
func BuildPaymentRequest(p Payee, rail Rail, amountMinor int64, note string) (PaymentRequest, error) {
	out := PaymentRequest{
		Rail: rail, RailLabel: rail.Label(),
		AmountMinor: amountMinor, Amount: Format(amountMinor, p.Market),
		Currency: p.Market.Currency(), Warning: standingWarning,
	}
	if amountMinor <= 0 {
		if rail == RailCash || rail == RailOther {
			out.Instruction = "Nothing is due on this ticket."
			return out, nil
		}
		return out, errors.New("there is nothing to request: this ticket has no amount due")
	}

	switch rail {
	case RailCash:
		out.Instruction = fmt.Sprintf("Take %s at the counter, then confirm it below once it is in the cash box.", out.Amount)

	case RailOther:
		out.Instruction = fmt.Sprintf("Settle %s however you have agreed, then confirm it below with a reference you can find again.", out.Amount)

	case RailUPI:
		if strings.TrimSpace(p.UPIVPA) == "" {
			return out, errors.New("no UPI address has been set for this attraction — put one in Settings, or take the money as cash")
		}
		link, err := UPIIntent(p.UPIVPA, p.Name, amountMinor, note)
		if err != nil {
			return out, err
		}
		out.Link, out.Payload = link, link
		out.Instruction = fmt.Sprintf("The visitor scans this with any UPI app, or taps the link on their own phone. %s is filled in for them; they must not change it.", out.Amount)

	case RailQRPh:
		if strings.TrimSpace(p.QRPhPayload) == "" {
			return out, errors.New("no QR Ph code has been set for this attraction — paste your bank's static code in Settings, or take the money as cash")
		}
		payload, err := QRPhWithAmount(p.QRPhPayload, amountMinor)
		if err != nil {
			return out, err
		}
		out.Payload = payload
		out.Instruction = fmt.Sprintf("The visitor scans this with their bank or wallet app. It is your own static QR Ph code re-issued for %s. Whether their app honours the amount is up to their bank, so check the figure they send.", out.Amount)

	case RailGCash:
		if strings.TrimSpace(p.WalletNo) == "" {
			return out, errors.New("no GCash or Maya number has been set for this attraction — put one in Settings, or take the money as cash")
		}
		number, err := WalletNumber(p.WalletNo)
		if err != nil {
			return out, err
		}
		out.Instruction = fmt.Sprintf("The visitor sends %s to %s from GCash or Maya. There is no code to scan: they type the number in. Read the reference back from them and record it when you confirm.", out.Amount, number)

	default:
		return out, fmt.Errorf("%q is not a payment method this tool knows", rail)
	}
	return out, nil
}
