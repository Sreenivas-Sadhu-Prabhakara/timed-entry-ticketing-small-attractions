package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/timed-entry-ticketing-small-attractions/internal/tickets"
)

// testServer starts the real handler over a real store in a temporary
// directory, so the tests exercise the path a browser takes rather than the
// domain package on its own.
func testServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "data.json"), filepath.Join(dir, "key.json"))
	if err != nil {
		t.Fatal(err)
	}
	ui, err := fs.Sub(webFiles, "web")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewServer(store, ui))
	t.Cleanup(srv.Close)
	return srv, store
}

func post(t *testing.T, srv *httptest.Server, path string, body any) (int, []byte) {
	t.Helper()
	return send(t, srv, http.MethodPost, path, body)
}

func put(t *testing.T, srv *httptest.Server, path string, body any) (int, []byte) {
	t.Helper()
	return send(t, srv, http.MethodPut, path, body)
}

func send(t *testing.T, srv *httptest.Server, method, path string, body any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func get(t *testing.T, srv *httptest.Server, path string) (int, []byte) {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func seedSlot(t *testing.T, srv *httptest.Server, capacity int) tickets.Date {
	t.Helper()
	day := tickets.NewDate(2026, time.December, 20)
	if err := postOK(t, srv, "/api/tariff", map[string]any{
		"code": "adult", "label": "Adult", "priceMinor": 15000, "note": "",
	}); err != nil {
		t.Fatal(err)
	}
	if err := postPutOK(t, srv, "/api/slot", map[string]any{
		"date": day.String(), "start": "10:00", "end": "10:30", "capacity": capacity, "note": "",
	}); err != nil {
		t.Fatal(err)
	}
	return day
}

func postOK(t *testing.T, srv *httptest.Server, path string, body any) error {
	t.Helper()
	status, raw := put(t, srv, path, body)
	if status != http.StatusOK {
		return errOf(raw)
	}
	return nil
}

func postPutOK(t *testing.T, srv *httptest.Server, path string, body any) error {
	t.Helper()
	status, raw := post(t, srv, path, body)
	if status != http.StatusOK {
		return errOf(raw)
	}
	return nil
}

type apiError struct {
	Error string `json:"error"`
}

func errOf(raw []byte) error {
	var e apiError
	_ = json.Unmarshal(raw, &e)
	if e.Error == "" {
		e.Error = string(raw)
	}
	return &stringError{e.Error}
}

type stringError struct{ s string }

func (e *stringError) Error() string { return e.s }

// ---------- the oversell test ----------
//
// This is the test the whole capacity design exists for. A slot has ONE place
// left. Many goroutines ask for it at the same instant, through the real HTTP
// handler, which net/http runs concurrently. Exactly one must be served.
//
// Without the lock held across the check and the append, every goroutine would
// read "1 free" before any of them wrote, and every one would be given a
// ticket. Run with -race as well as plainly.
func TestConcurrentIssueCannotOversellTheLastPlace(t *testing.T) {
	srv, store := testServer(t)
	day := seedSlot(t, srv, 1)
	slotID := day.String() + "T10:00"

	const racers = 24
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded []string
		refused   int
		other     []string
	)
	start := make(chan struct{})
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // line them all up on the same instant
			status, raw := post(t, srv, "/api/ticket", map[string]any{
				"slotId": slotID,
				"holder": "",
				"party":  []map[string]any{{"tariffCode": "adult", "count": 1}},
				"rail":   "cash",
			})
			mu.Lock()
			defer mu.Unlock()
			switch status {
			case http.StatusOK:
				var body struct {
					Issued struct {
						Ticket struct {
							ID string `json:"id"`
						} `json:"ticket"`
					} `json:"issued"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					other = append(other, err.Error())
					return
				}
				succeeded = append(succeeded, body.Issued.Ticket.ID)
			case http.StatusConflict:
				refused++
			default:
				other = append(other, string(raw))
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(other) > 0 {
		t.Fatalf("unexpected responses: %v", other)
	}
	if len(succeeded) != 1 {
		t.Fatalf("%d of %d requests were given the last place: %v — the slot was oversold", len(succeeded), racers, succeeded)
	}
	if refused != racers-1 {
		t.Fatalf("%d refusals, want %d", refused, racers-1)
	}

	// And the register agrees: one ticket, one place, none free.
	store.Read(func(reg *tickets.Register) {
		slot := reg.State().Slots[slotID]
		if slot.Taken != 1 || slot.Free() != 0 {
			t.Fatalf("slot holds %d of %d after the race", slot.Taken, slot.Capacity)
		}
		if n := len(slot.Tickets); n != 1 {
			t.Fatalf("%d tickets landed in the slot", n)
		}
		if result := reg.Verify(); !result.OK {
			t.Fatalf("the chain broke under concurrent writes: %s", result.Detail)
		}
	})
}

// The same race on a bigger slot: the total issued must never exceed the
// capacity, and the places taken must equal the tickets issued.
func TestConcurrentIssueRespectsALargerCapacity(t *testing.T) {
	srv, store := testServer(t)
	day := seedSlot(t, srv, 10)
	slotID := day.String() + "T10:00"

	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	start := make(chan struct{})
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			status, _ := post(t, srv, "/api/ticket", map[string]any{
				"slotId": slotID,
				"holder": "",
				"party":  []map[string]any{{"tariffCode": "adult", "count": 2}},
				"rail":   "cash",
			})
			mu.Lock()
			if status == http.StatusOK {
				ok++
			}
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()

	if ok != 5 {
		t.Fatalf("%d parties of two were sold into a slot of ten places", ok)
	}
	store.Read(func(reg *tickets.Register) {
		slot := reg.State().Slots[slotID]
		if slot.Taken != 10 || slot.Free() != 0 {
			t.Fatalf("slot holds %d of %d", slot.Taken, slot.Capacity)
		}
	})
}

// ---------- the whole flow, over HTTP ----------

func TestCounterToGateFlow(t *testing.T) {
	srv, _ := testServer(t)
	day := seedSlot(t, srv, 20)
	slotID := day.String() + "T10:00"

	status, raw := post(t, srv, "/api/ticket", map[string]any{
		"slotId": slotID, "holder": "Mrs Fernandez",
		"party": []map[string]any{{"tariffCode": "adult", "count": 2}},
		"rail":  "cash",
	})
	if status != http.StatusOK {
		t.Fatalf("issue failed: %s", errOf(raw))
	}
	var issued struct {
		Issued struct {
			Ticket   *tickets.TicketState    `json:"ticket"`
			CodeText string                  `json:"codeText"`
			Payment  *tickets.PaymentRequest `json:"payment"`
		} `json:"issued"`
	}
	if err := json.Unmarshal(raw, &issued); err != nil {
		t.Fatal(err)
	}
	ticket := issued.Issued.Ticket
	if ticket.Status() != tickets.StatusAwaitingPayment {
		t.Fatalf("a new ticket is awaiting payment, got %s", ticket.Status())
	}
	if issued.Issued.Payment == nil || issued.Issued.Payment.Warning == "" {
		t.Fatal("no payment warning came back with the ticket")
	}

	// The gate refuses it: nobody has confirmed the money.
	scan := scanAt(t, srv, issued.Issued.CodeText, day, "10:05")
	if scan.OK || scan.Outcome != tickets.ScanPaymentNotConfirmed {
		t.Fatalf("an unpaid ticket got %s through the API", scan.Outcome)
	}

	// Somebody looks at the cash box and says so.
	if status, raw := post(t, srv, "/api/payment/confirm", map[string]any{
		"ticketId": ticket.ID, "amountMinor": 30000, "rail": "cash",
		"reference": "cash box", "confirmedBy": "Lito", "occurredOn": day.String(),
		"note": "", "seen": true,
	}); status != http.StatusOK {
		t.Fatalf("confirm failed: %s", errOf(raw))
	}

	// Now it admits, once.
	first := scanAt(t, srv, issued.Issued.CodeText, day, "10:05")
	if !first.OK {
		t.Fatalf("a paid ticket was refused: %s / %s", first.Outcome, first.Detail)
	}
	second := scanAt(t, srv, issued.Issued.CodeText, day, "10:06")
	if second.OK || second.Outcome != tickets.ScanAlreadyAdmitted {
		t.Fatalf("second scan gave %s", second.Outcome)
	}

	// The QR renders, as SVG and as PNG.
	if status, body := get(t, srv, "/api/ticket.svg?id="+ticket.ID); status != http.StatusOK ||
		!strings.HasPrefix(string(body), "<svg") {
		t.Fatalf("ticket SVG: %d %.60s", status, body)
	}
	if status, body := get(t, srv, "/api/ticket.png?id="+ticket.ID); status != http.StatusOK ||
		!bytes.HasPrefix(body, []byte("\x89PNG")) {
		t.Fatalf("ticket PNG: %d", status)
	}

	// And the takings are replayed, not stored.
	status, raw = get(t, srv, "/api/tickets?date="+day.String())
	if status != http.StatusOK {
		t.Fatalf("tickets: %s", errOf(raw))
	}
	var board struct {
		Takings tickets.Takings `json:"takings"`
	}
	if err := json.Unmarshal(raw, &board); err != nil {
		t.Fatal(err)
	}
	if board.Takings.NetMinor != 30000 || board.Takings.Admitted != 1 || board.Takings.Places != 2 {
		t.Fatalf("takings: %+v", board.Takings)
	}
}

func scanAt(t *testing.T, srv *httptest.Server, code string, on tickets.Date, at string) tickets.ScanResult {
	t.Helper()
	status, raw := post(t, srv, "/api/scan", map[string]any{"code": code, "on": on.String(), "at": at})
	if status != http.StatusOK {
		t.Fatalf("the gate must answer with a verdict, not an HTTP error: %d %s", status, raw)
	}
	var result tickets.ScanResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Headline == "" {
		t.Fatal("a scan verdict with no headline is a silent gate")
	}
	return result
}

// A refused scan comes back 200 with a verdict. If it came back as an HTTP
// error the gate screen would show a browser error page and the person on the
// gate would not know why somebody was turned away.
func TestRefusedScanIsAVerdictNotAnError(t *testing.T) {
	srv, _ := testServer(t)
	day := seedSlot(t, srv, 5)
	for _, code := range []string{"", "https://example.test/x", "OMSME-TET1|rubbish"} {
		result := scanAt(t, srv, code, day, "10:05")
		if result.OK {
			t.Errorf("%q was admitted", code)
		}
		if !strings.Contains(result.Headline, "REFUSED") {
			t.Errorf("%q: quiet refusal %q", code, result.Headline)
		}
	}
}

// ---------- settings ----------

func TestSettingsValidateBeforeTheySave(t *testing.T) {
	srv, _ := testServer(t)

	bad := []map[string]any{
		{"market": "US"},
		{"upiVpa": "not a vpa"},
		{"qrPhPayload": "not an EMV payload"},
		{"walletNumber": "12345"},
		{"graceBeforeMinutes": -1},
		{"graceAfterMinutes": tickets.MaxGraceMinutes + 1},
	}
	for _, body := range bad {
		if status, _ := put(t, srv, "/api/settings", body); status != http.StatusBadRequest {
			t.Errorf("%v was accepted (status %d)", body, status)
		}
	}

	if status, raw := put(t, srv, "/api/settings", map[string]any{
		"name": "Hill Cave Trust", "market": "IN", "upiVpa": "cave.trust@okicici",
		"graceBeforeMinutes": 5, "graceAfterMinutes": 5,
	}); status != http.StatusOK {
		t.Fatalf("a valid settings change was refused: %s", errOf(raw))
	}

	status, raw := get(t, srv, "/api/state")
	if status != http.StatusOK {
		t.Fatal(errOf(raw))
	}
	var state struct {
		Attraction tickets.Attraction  `json:"attraction"`
		Chain      tickets.ChainResult `json:"chain"`
		KeyFP      string              `json:"keyFingerprint"`
		Warning    string              `json:"paymentWarning"`
		Rails      []struct {
			Code  string `json:"code"`
			Ready bool   `json:"ready"`
		} `json:"rails"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if state.Attraction.UPIVPA != "cave.trust@okicici" || state.Attraction.GraceBefore != 5 {
		t.Fatalf("settings did not stick: %+v", state.Attraction)
	}
	if !state.Chain.OK || state.KeyFP == "" || state.Warning == "" {
		t.Fatalf("state is missing the chain, the key or the warning: %+v", state)
	}
	// The UPI rail is now usable and the counter is told so.
	var upiReady bool
	for _, rail := range state.Rails {
		if rail.Code == "upi" {
			upiReady = rail.Ready
		}
	}
	if !upiReady {
		t.Fatal("the UPI rail should be ready once an address is set")
	}
}

// Asking to see a payment QR is a GET and must not record a payment request.
func TestSeeingAPaymentCodeDoesNotRecordAnything(t *testing.T) {
	srv, store := testServer(t)
	if status, raw := put(t, srv, "/api/settings", map[string]any{
		"market": "IN", "upiVpa": "cave@okicici", "name": "Cave",
	}); status != http.StatusOK {
		t.Fatal(errOf(raw))
	}
	day := seedSlot(t, srv, 5)
	status, raw := post(t, srv, "/api/ticket", map[string]any{
		"slotId": day.String() + "T10:00", "holder": "",
		"party": []map[string]any{{"tariffCode": "adult", "count": 1}}, "rail": "upi",
	})
	if status != http.StatusOK {
		t.Fatal(errOf(raw))
	}
	var before int
	store.Read(func(reg *tickets.Register) { before = len(reg.Entries) })

	if status, body := get(t, srv, "/api/pay.svg?id=T-0001&rail=upi"); status != http.StatusOK ||
		!strings.HasPrefix(string(body), "<svg") {
		t.Fatalf("payment SVG: %d %.60s", status, body)
	}
	var after int
	store.Read(func(reg *tickets.Register) { after = len(reg.Entries) })
	if after != before {
		t.Fatalf("looking at a payment code appended %d entries", after-before)
	}
}

func TestLedgerAndVerifyEndpoints(t *testing.T) {
	srv, _ := testServer(t)
	day := seedSlot(t, srv, 5)
	if status, raw := post(t, srv, "/api/ticket", map[string]any{
		"slotId": day.String() + "T10:00", "holder": "",
		"party": []map[string]any{{"tariffCode": "adult", "count": 1}}, "rail": "cash",
	}); status != http.StatusOK {
		t.Fatal(errOf(raw))
	}

	status, raw := get(t, srv, "/api/ledger")
	if status != http.StatusOK {
		t.Fatal(errOf(raw))
	}
	var ledger struct {
		Entries []tickets.Entry     `json:"entries"`
		Total   int                 `json:"total"`
		Chain   tickets.ChainResult `json:"chain"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatal(err)
	}
	if ledger.Total != len(ledger.Entries) || !ledger.Chain.OK {
		t.Fatalf("ledger: total %d, entries %d, chain %+v", ledger.Total, len(ledger.Entries), ledger.Chain)
	}
	// Newest first.
	if ledger.Entries[0].Seq != ledger.Total {
		t.Fatalf("the ledger should read newest first, first row is seq %d of %d", ledger.Entries[0].Seq, ledger.Total)
	}

	if status, raw := get(t, srv, "/api/verify"); status != http.StatusOK || !bytes.Contains(raw, []byte(`"ok":true`)) {
		t.Fatalf("verify: %d %s", status, raw)
	}
	if status, raw := get(t, srv, "/api/publickey.pem"); status != http.StatusOK ||
		!bytes.HasPrefix(raw, []byte("-----BEGIN PUBLIC KEY-----")) {
		t.Fatalf("public key: %d %.40s", status, raw)
	}
	if status, raw := get(t, srv, "/api/register.csv"); status != http.StatusOK ||
		!bytes.HasPrefix(raw, []byte("ticket,slot,date")) {
		t.Fatalf("csv: %d %.60s", status, raw)
	}
}

func TestADayOfSlotsIsLaidOutInOneGo(t *testing.T) {
	srv, _ := testServer(t)
	day := tickets.NewDate(2026, time.December, 21)
	status, raw := post(t, srv, "/api/slot/day", map[string]any{
		"date": day.String(), "from": "09:00", "to": "12:00",
		"everyMinutes": 30, "lengthMinutes": 30, "capacity": 15, "note": "guided",
	})
	if status != http.StatusOK {
		t.Fatalf("laying out a day failed: %s", errOf(raw))
	}
	var out struct {
		Opened  []*tickets.SlotState `json:"opened"`
		Skipped []string             `json:"skipped"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Opened) != 6 {
		t.Fatalf("%d slots opened between 09:00 and 12:00 every 30 minutes, want 6", len(out.Opened))
	}
	if out.Opened[0].Start.String() != "09:00" || out.Opened[5].Start.String() != "11:30" {
		t.Fatalf("first %s, last %s", out.Opened[0].Start, out.Opened[5].Start)
	}

	// Doing it again skips every slot by name rather than replacing capacity
	// somebody may already have sold against.
	status, raw = post(t, srv, "/api/slot/day", map[string]any{
		"date": day.String(), "from": "09:00", "to": "12:00",
		"everyMinutes": 30, "lengthMinutes": 30, "capacity": 1, "note": "",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("a second identical day should be refused, got %d %s", status, raw)
	}
	if !strings.Contains(string(raw), "already starts at") {
		t.Fatalf("the refusal should name the clash: %s", raw)
	}
}

func TestUnknownFieldsInARequestAreRefused(t *testing.T) {
	srv, _ := testServer(t)
	if status, _ := post(t, srv, "/api/scan", map[string]any{"code": "x", "paid": true}); status != http.StatusBadRequest {
		t.Fatal("a request carrying an unexpected field was accepted")
	}
}
