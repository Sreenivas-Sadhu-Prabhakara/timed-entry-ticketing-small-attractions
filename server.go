package main

import (
	"embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/sreenivas-sadhu-prabhakara/timed-entry-ticketing-small-attractions/internal/qr"
	"github.com/sreenivas-sadhu-prabhakara/timed-entry-ticketing-small-attractions/internal/tickets"
)

//go:embed web
var webFiles embed.FS

// maxBodyBytes caps every request body. The interface never sends anything
// large.
const maxBodyBytes = 1 << 20 // 1 MiB

// Server wires the local web interface and the JSON API over one Store.
// Everything is same-origin: the interface is served from the binary and talks
// to /api on the same loopback address. There is no other origin involved and
// no outbound request of any kind.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))

	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/slots", s.handleSlots)
	s.mux.HandleFunc("GET /api/tickets", s.handleTickets)
	s.mux.HandleFunc("GET /api/ticket", s.handleTicket)
	s.mux.HandleFunc("GET /api/ticket.svg", s.handleTicketQR)
	s.mux.HandleFunc("GET /api/ticket.png", s.handleTicketPNG)
	s.mux.HandleFunc("GET /api/pay.svg", s.handlePayQR)
	s.mux.HandleFunc("GET /api/ledger", s.handleLedger)
	s.mux.HandleFunc("GET /api/verify", s.handleVerify)
	s.mux.HandleFunc("GET /api/publickey.pem", s.handlePublicKey)
	s.mux.HandleFunc("GET /api/register.csv", s.handleExportCSV)

	s.mux.HandleFunc("POST /api/slot", s.handleOpenSlot)
	s.mux.HandleFunc("POST /api/slot/day", s.handleOpenDay)
	s.mux.HandleFunc("PUT /api/slot", s.handleReviseSlot)
	s.mux.HandleFunc("POST /api/slot/close", s.handleCloseSlot)

	s.mux.HandleFunc("POST /api/ticket", s.handleIssue)
	s.mux.HandleFunc("POST /api/ticket/void", s.handleVoid)
	s.mux.HandleFunc("POST /api/payment/request", s.handleRequestPayment)
	s.mux.HandleFunc("POST /api/payment/confirm", s.handleConfirmPayment)
	s.mux.HandleFunc("POST /api/payment/reverse", s.handleReversePayment)
	s.mux.HandleFunc("POST /api/scan", s.handleScan)

	s.mux.HandleFunc("PUT /api/settings", s.handleSettings)
	s.mux.HandleFunc("PUT /api/tariff", s.handlePutTariff)
	s.mux.HandleFunc("DELETE /api/tariff", s.handleDeleteTariff)
}

// ---------- reads ----------

type stateResponse struct {
	Today      tickets.Date        `json:"today"`
	Now        tickets.Clock       `json:"now"`
	DataFile   string              `json:"dataFile"`
	KeyFile    string              `json:"keyFile"`
	KeyFP      string              `json:"keyFingerprint"`
	PublicKey  string              `json:"publicKey"`
	Attraction tickets.Attraction  `json:"attraction"`
	Tariffs    []tickets.Tariff    `json:"tariffs"`
	Currency   string              `json:"currency"`
	Symbol     string              `json:"symbol"`
	MinorName  string              `json:"minorName"`
	Chain      tickets.ChainResult `json:"chain"`
	Entries    int                 `json:"entries"`
	Rails      []railInfo          `json:"rails"`
	Defaults   defaultsInfo        `json:"defaults"`
	Warning    string              `json:"paymentWarning"`
}

type railInfo struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	// Ready is false when the attraction has not given the details this rail
	// needs. The counter is told before it tries, not after.
	Ready bool   `json:"ready"`
	Why   string `json:"why"`
}

type defaultsInfo struct {
	GraceBefore int `json:"graceBefore"`
	GraceAfter  int `json:"graceAfter"`
	MaxCapacity int `json:"maxCapacity"`
	MaxPlaces   int `json:"maxPlacesPerTicket"`
	MaxGrace    int `json:"maxGraceMinutes"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	out := stateResponse{
		Today:     tickets.Today(),
		Now:       tickets.NowClock(),
		DataFile:  s.store.Path(),
		KeyFile:   s.store.KeyPath(),
		KeyFP:     s.store.Key().Fingerprint(),
		PublicKey: s.store.Key().PublicBase64(),
		Tariffs:   []tickets.Tariff{},
		Warning:   tickets.PaymentWarning(),
		Defaults: defaultsInfo{
			GraceBefore: tickets.GraceBeforeDefault, GraceAfter: tickets.GraceAfterDefault,
			MaxCapacity: tickets.MaxCapacity, MaxPlaces: tickets.MaxPlacesPerTicket,
			MaxGrace: tickets.MaxGraceMinutes,
		},
	}
	s.store.Read(func(reg *tickets.Register) {
		out.Attraction = reg.Attraction
		out.Tariffs = append(out.Tariffs, reg.Tariffs...)
		out.Chain = reg.Verify()
		out.Entries = len(reg.Entries)
		out.Currency = reg.Attraction.Market.Currency()
		out.Symbol = reg.Attraction.Market.Symbol()
		out.MinorName = reg.Attraction.Market.MinorName()
		out.Rails = railsFor(reg)
	})
	writeJSON(w, http.StatusOK, out)
}

// railsFor says which payment rails are usable right now and why not, so the
// counter is never offered a method that will fail when they pick it.
func railsFor(reg *tickets.Register) []railInfo {
	a := reg.Attraction
	rails := []railInfo{{Code: string(tickets.RailCash), Label: tickets.RailCash.Label(), Ready: true}}
	if a.Market == tickets.India {
		info := railInfo{Code: string(tickets.RailUPI), Label: tickets.RailUPI.Label()}
		if info.Ready = tickets.ValidVPA(a.UPIVPA); !info.Ready {
			info.Why = "no UPI address set in Settings"
		}
		rails = append(rails, info)
	} else {
		qrph := railInfo{Code: string(tickets.RailQRPh), Label: tickets.RailQRPh.Label()}
		if _, err := tickets.CheckQRPh(a.QRPhPayload); err != nil {
			qrph.Why = "no valid static QR Ph code pasted in Settings"
		} else {
			qrph.Ready = true
		}
		rails = append(rails, qrph)
		wallet := railInfo{Code: string(tickets.RailGCash), Label: tickets.RailGCash.Label()}
		if _, err := tickets.WalletNumber(a.WalletNo); err != nil {
			wallet.Why = "no GCash or Maya number set in Settings"
		} else {
			wallet.Ready = true
		}
		rails = append(rails, wallet)
	}
	return append(rails, railInfo{Code: string(tickets.RailOther), Label: tickets.RailOther.Label(), Ready: true})
}

type slotsResponse struct {
	Date  tickets.Date         `json:"date"`
	All   bool                 `json:"allDates"`
	Slots []*tickets.SlotState `json:"slots"`
}

func (s *Server) handleSlots(w http.ResponseWriter, r *http.Request) {
	date, err := tickets.ParseDate(r.URL.Query().Get("date"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out := slotsResponse{Date: date, All: date.Zero(), Slots: []*tickets.SlotState{}}
	s.store.Read(func(reg *tickets.Register) {
		for _, slot := range reg.State().SlotList() {
			if out.All || slot.Date.Compare(date) == 0 {
				out.Slots = append(out.Slots, slot)
			}
		}
	})
	writeJSON(w, http.StatusOK, out)
}

type ticketsResponse struct {
	Date    tickets.Date           `json:"date"`
	SlotID  string                 `json:"slotId"`
	Tickets []*tickets.TicketState `json:"tickets"`
	Takings tickets.Takings        `json:"takings"`
}

func (s *Server) handleTickets(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	date, err := tickets.ParseDate(query.Get("date"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	slotID := strings.TrimSpace(query.Get("slot"))
	out := ticketsResponse{Date: date, SlotID: slotID, Tickets: []*tickets.TicketState{}}
	s.store.Read(func(reg *tickets.Register) {
		state := reg.State()
		for _, t := range state.TicketList() {
			if slotID != "" && t.SlotID != slotID {
				continue
			}
			if !date.Zero() {
				slot := state.Slots[t.SlotID]
				if slot == nil || slot.Date.Compare(date) != 0 {
					continue
				}
			}
			out.Tickets = append(out.Tickets, t)
		}
	})
	out.Takings = tickets.Sum(out.Tickets)
	writeJSON(w, http.StatusOK, out)
}

type ticketResponse struct {
	Ticket   *tickets.TicketState `json:"ticket"`
	Slot     *tickets.SlotState   `json:"slot"`
	Code     tickets.TicketCode   `json:"code"`
	CodeText string               `json:"codeText"`
	Warning  string               `json:"paymentWarning"`
}

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	var out ticketResponse
	var missing error
	s.store.Read(func(reg *tickets.Register) {
		state := reg.State()
		t := state.Tickets[id]
		if t == nil {
			missing = fmt.Errorf("there is no ticket %q on the register", id)
			return
		}
		code, err := reg.CodeFor(id, s.store.Key())
		if err != nil {
			missing = err
			return
		}
		out = ticketResponse{Ticket: t, Slot: state.Slots[t.SlotID], Code: code,
			CodeText: code.Text(), Warning: tickets.PaymentWarning()}
	})
	if missing != nil {
		writeError(w, http.StatusNotFound, missing)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ticketCodeText rebuilds a ticket's signed code. It is derived from the
// ledger and the key, so reprinting a ticket is always the same ticket.
func (s *Server) ticketCodeText(id string) (string, error) {
	var text string
	var err error
	s.store.Read(func(reg *tickets.Register) {
		var code tickets.TicketCode
		code, err = reg.CodeFor(id, s.store.Key())
		text = code.Text()
	})
	return text, err
}

func (s *Server) handleTicketQR(w http.ResponseWriter, r *http.Request) {
	text, err := s.ticketCodeText(strings.TrimSpace(r.URL.Query().Get("id")))
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeQRSVG(w, text)
}

func (s *Server) handleTicketPNG(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	text, err := s.ticketCodeText(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	code, err := qr.Encode(text)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	raw, err := code.PNG(6)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// The ticket number is in the filename; the holder's name never is.
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "ticket-"+id+".png"))
	_, _ = w.Write(raw)
}

// handlePayQR renders a payment request as a QR. It is a GET and it writes
// nothing: asking to see a code is not asking for money.
func (s *Server) handlePayQR(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id := strings.TrimSpace(query.Get("id"))
	rail, err := tickets.ParseRail(query.Get("rail"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var payload string
	var failed error
	s.store.Read(func(reg *tickets.Register) {
		t := reg.State().Tickets[id]
		if t == nil {
			failed = fmt.Errorf("there is no ticket %q on the register", id)
			return
		}
		owed := t.OutstandingMinor()
		if owed < 0 {
			owed = 0
		}
		request, err := tickets.BuildPaymentRequest(reg.Payee(), rail, owed, "Ticket "+id)
		if err != nil {
			failed = err
			return
		}
		if request.Payload == "" {
			failed = fmt.Errorf("%s has no code to scan — read the instruction instead", rail.Label())
			return
		}
		payload = request.Payload
	})
	if failed != nil {
		writeError(w, http.StatusBadRequest, failed)
		return
	}
	writeQRSVG(w, payload)
}

func writeQRSVG(w http.ResponseWriter, text string) {
	code, err := qr.Encode(text)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	_, _ = io.WriteString(w, code.SVG())
}

type ledgerResponse struct {
	Entries []tickets.Entry     `json:"entries"`
	Total   int                 `json:"total"`
	Chain   tickets.ChainResult `json:"chain"`
}

func (s *Server) handleLedger(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 5000 {
			limit = n
		}
	}
	out := ledgerResponse{Entries: []tickets.Entry{}}
	s.store.Read(func(reg *tickets.Register) {
		out.Total = len(reg.Entries)
		out.Chain = reg.Verify()
		from := len(reg.Entries) - limit
		if from < 0 {
			from = 0
		}
		// newest first, which is what somebody looking at a gate log wants
		for i := len(reg.Entries) - 1; i >= from; i-- {
			out.Entries = append(out.Entries, reg.Entries[i])
		}
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var out tickets.ChainResult
	s.store.Read(func(reg *tickets.Register) { out = reg.Verify() })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePublicKey(w http.ResponseWriter, r *http.Request) {
	pem, err := s.store.Key().PEM()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="ticket-signing-public-key.pem"`)
	_, _ = io.WriteString(w, pem)
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	date, err := tickets.ParseDate(r.URL.Query().Get("date"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ticket-register.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"ticket", "slot", "date", "start", "end", "places", "status",
		"due_minor", "confirmed_minor", "reversed_minor", "outstanding_minor", "currency",
		"method", "issued_recorded_at", "admitted_at", "refused_scans", "holder"})
	s.store.Read(func(reg *tickets.Register) {
		state := reg.State()
		for _, t := range state.TicketList() {
			slot := state.Slots[t.SlotID]
			if !date.Zero() && (slot == nil || slot.Date.Compare(date) != 0) {
				continue
			}
			row := []string{t.ID, t.SlotID, "", "", "", strconv.Itoa(t.Places), string(t.Status()),
				strconv.FormatInt(t.DueMinor, 10), strconv.FormatInt(t.ConfirmedMinor, 10),
				strconv.FormatInt(t.ReversedMinor, 10), strconv.FormatInt(t.OutstandingMinor(), 10),
				t.Currency, t.Method, t.IssuedAt, t.AdmittedAt, strconv.Itoa(t.RefusedScans), t.Holder}
			if slot != nil {
				row[2], row[3], row[4] = slot.Date.String(), slot.Start.String(), slot.End.String()
			}
			_ = cw.Write(row)
		}
	})
	cw.Flush()
}

// ---------- writes ----------

type slotRequest struct {
	Date     tickets.Date  `json:"date"`
	Start    tickets.Clock `json:"start"`
	End      tickets.Clock `json:"end"`
	Capacity int           `json:"capacity"`
	Note     string        `json:"note"`
}

func (s *Server) handleOpenSlot(w http.ResponseWriter, r *http.Request) {
	var in slotRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var slot *tickets.SlotState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		slot, err = reg.OpenSlot(in.Date, in.Start, in.End, in.Capacity, in.Note)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, slot)
}

type dayRequest struct {
	Date     tickets.Date  `json:"date"`
	From     tickets.Clock `json:"from"`
	To       tickets.Clock `json:"to"`
	Every    int           `json:"everyMinutes"`
	Length   int           `json:"lengthMinutes"`
	Capacity int           `json:"capacity"`
	Note     string        `json:"note"`
}

type dayResponse struct {
	Opened  []*tickets.SlotState `json:"opened"`
	Skipped []string             `json:"skipped"`
}

// handleOpenDay lays out a whole day of slots in one go, which is how an
// attraction actually sets up: open at 09:00, close at 17:00, a party in every
// half hour. Slots that already exist are skipped and named rather than
// silently replaced — replacing one would change a capacity somebody has
// already sold against.
func (s *Server) handleOpenDay(w http.ResponseWriter, r *http.Request) {
	var in dayRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if in.Every < 5 || in.Every > 720 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("slots every %d minutes is not something this tool will lay out: use between 5 and 720", in.Every))
		return
	}
	if in.Length < 1 || in.Length > 720 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("a slot %d minutes long is not something this tool will lay out: use between 1 and 720", in.Length))
		return
	}
	if !in.From.Set() || !in.To.Set() || in.To <= in.From {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the day runs from a start time to a later end time"))
		return
	}
	out := dayResponse{Opened: []*tickets.SlotState{}, Skipped: []string{}}
	if err := s.store.Write(func(reg *tickets.Register) error {
		for start := in.From; start <= in.To-tickets.Clock(in.Length); start += tickets.Clock(in.Every) {
			slot, err := reg.OpenSlot(in.Date, start, start+tickets.Clock(in.Length), in.Capacity, in.Note)
			if err != nil {
				out.Skipped = append(out.Skipped, fmt.Sprintf("%s: %s", start, err.Error()))
				continue
			}
			out.Opened = append(out.Opened, slot)
		}
		if len(out.Opened) == 0 {
			return fmt.Errorf("no slot could be opened: %s", strings.Join(out.Skipped, "; "))
		}
		return nil
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type reviseRequest struct {
	SlotID   string `json:"slotId"`
	Capacity int    `json:"capacity"`
	Note     string `json:"note"`
}

func (s *Server) handleReviseSlot(w http.ResponseWriter, r *http.Request) {
	var in reviseRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var slot *tickets.SlotState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		slot, err = reg.ReviseSlot(in.SlotID, in.Capacity, in.Note)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, slot)
}

func (s *Server) handleCloseSlot(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SlotID string `json:"slotId"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var slot *tickets.SlotState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		slot, err = reg.CloseSlot(in.SlotID)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, slot)
}

// handleIssue is the only path that brings a ticket into existence. The
// capacity check lives inside the same locked write as the append, so two
// requests for the last place cannot both succeed.
func (s *Server) handleIssue(w http.ResponseWriter, r *http.Request) {
	var in tickets.IssueRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var issued *tickets.Issued
	err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		issued, err = reg.Issue(in, s.store.Key())
		return err
	})
	if err != nil {
		// A ticket may have been issued even though the payment request could
		// not be prepared. Say both things rather than only the failure.
		status := http.StatusConflict
		if issued == nil {
			writeError(w, status, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"issued": issued, "warning": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"issued": issued})
}

func (s *Server) handleVoid(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TicketID string `json:"ticketId"`
		Reason   string `json:"reason"`
		By       string `json:"by"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var t *tickets.TicketState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		t, err = reg.VoidTicket(in.TicketID, in.Reason, in.By)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleRequestPayment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TicketID string `json:"ticketId"`
		Rail     string `json:"rail"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	rail, err := tickets.ParseRail(in.Rail)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var request tickets.PaymentRequest
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		request, err = reg.RequestPayment(in.TicketID, rail)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, request)
}

// handleConfirmPayment is the human act. Nothing else in this program appends
// a payment-confirmed entry.
func (s *Server) handleConfirmPayment(w http.ResponseWriter, r *http.Request) {
	var in tickets.Confirmation
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var t *tickets.TicketState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		t, err = reg.ConfirmPayment(in)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleReversePayment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TicketID    string       `json:"ticketId"`
		AmountMinor int64        `json:"amountMinor"`
		Reason      string       `json:"reason"`
		By          string       `json:"by"`
		OccurredOn  tickets.Date `json:"occurredOn"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var t *tickets.TicketState
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		t, err = reg.ReversePayment(in.TicketID, in.AmountMinor, in.Reason, in.By, in.OccurredOn)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// handleScan is the gate. It always returns 200 with a verdict: a refusal is
// an answer, not a failed request, and the gate screen must show it rather
// than an HTTP error page.
func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string        `json:"code"`
		On   tickets.Date  `json:"on"`
		At   tickets.Clock `json:"at"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var result tickets.ScanResult
	if err := s.store.Write(func(reg *tickets.Register) error {
		var err error
		result, err = reg.Scan(in.Code, s.store.Key().Public(), in.On, in.At)
		return err
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type settingsRequest struct {
	Name        *string `json:"name"`
	Market      *string `json:"market"`
	Place       *string `json:"place"`
	UPIVPA      *string `json:"upiVpa"`
	QRPhPayload *string `json:"qrPhPayload"`
	WalletNo    *string `json:"walletNumber"`
	GraceBefore *int    `json:"graceBeforeMinutes"`
	GraceAfter  *int    `json:"graceAfterMinutes"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.Write(func(reg *tickets.Register) error {
		a := &reg.Attraction
		if in.Name != nil {
			a.Name = clipText(*in.Name)
		}
		if in.Place != nil {
			a.Place = clipText(*in.Place)
		}
		if in.Market != nil {
			market, err := tickets.ParseMarket(*in.Market)
			if err != nil {
				return err
			}
			a.Market = market
		}
		if in.UPIVPA != nil {
			vpa := strings.TrimSpace(*in.UPIVPA)
			if vpa != "" && !tickets.ValidVPA(vpa) {
				return fmt.Errorf("%q is not a UPI address (it should look like name@bank)", vpa)
			}
			a.UPIVPA = vpa
		}
		if in.QRPhPayload != nil {
			payload := strings.TrimSpace(*in.QRPhPayload)
			if payload != "" {
				if _, err := tickets.CheckQRPh(payload); err != nil {
					return err
				}
			}
			a.QRPhPayload = payload
		}
		if in.WalletNo != nil {
			number := strings.TrimSpace(*in.WalletNo)
			if number != "" {
				if _, err := tickets.WalletNumber(number); err != nil {
					return err
				}
			}
			a.WalletNo = number
		}
		for field, target := range map[string]*int{"before": in.GraceBefore, "after": in.GraceAfter} {
			if target == nil {
				continue
			}
			if *target < 0 || *target > tickets.MaxGraceMinutes {
				return fmt.Errorf("the grace %s the slot must be between 0 and %d minutes", field, tickets.MaxGraceMinutes)
			}
		}
		if in.GraceBefore != nil {
			a.GraceBefore = *in.GraceBefore
		}
		if in.GraceAfter != nil {
			a.GraceAfter = *in.GraceAfter
		}
		reg.Normalise()
		return nil
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.handleState(w, r)
}

func (s *Server) handlePutTariff(w http.ResponseWriter, r *http.Request) {
	var in tickets.Tariff
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.Write(func(reg *tickets.Register) error { return reg.PutTariff(in) }); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.handleState(w, r)
}

func (s *Server) handleDeleteTariff(w http.ResponseWriter, r *http.Request) {
	code := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("code")))
	if err := s.store.Write(func(reg *tickets.Register) error { return reg.RemoveTariff(code) }); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	s.handleState(w, r)
}

// ---------- plumbing ----------

func clipText(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= tickets.MaxTextLen {
		return s
	}
	return string(r[:tickets.MaxTextLen])
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
