package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/timed-entry-ticketing-small-attractions/internal/tickets"
)

func TestStoreRoundTripsTheLedger(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data.json")
	keyPath := filepath.Join(dir, "key.json")

	store, err := OpenStore(dataPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is written until something is saved, so just looking leaves no
	// file behind.
	if _, err := os.Stat(dataPath); !os.IsNotExist(err) {
		t.Fatal("opening the store created the data file")
	}

	day := tickets.NewDate(2026, time.December, 20)
	if err := store.Write(func(reg *tickets.Register) error {
		if err := reg.PutTariff(tickets.Tariff{Code: "adult", Label: "Adult", PriceMinor: 15000}); err != nil {
			return err
		}
		_, err := reg.OpenSlot(day, 600, 630, 8, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var issuedID string
	if err := store.Write(func(reg *tickets.Register) error {
		issued, err := reg.Issue(tickets.IssueRequest{SlotID: "2026-12-20T10:00",
			Party: []tickets.PartyRequest{{TariffCode: "adult", Count: 3}}, Rail: "cash"}, store.Key())
		if err != nil {
			return err
		}
		issuedID = issued.Ticket.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenStore(dataPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Read(func(reg *tickets.Register) {
		if result := reg.Verify(); !result.OK {
			t.Fatalf("the chain did not survive the round trip: %s", result.Detail)
		}
		ticket := reg.State().Tickets[issuedID]
		if ticket == nil || ticket.Places != 3 || ticket.DueMinor != 45000 {
			t.Fatalf("the ticket did not survive the round trip: %+v", ticket)
		}
		slot := reg.State().Slots["2026-12-20T10:00"]
		if slot.Taken != 3 || slot.Free() != 5 {
			t.Fatalf("the slot came back holding %d of %d", slot.Taken, slot.Capacity)
		}
	})
	// The same key came back, so tickets issued before the restart still
	// verify at the gate.
	if reopened.Key().Fingerprint() != store.Key().Fingerprint() {
		t.Fatal("the signing key changed across a restart — every ticket already issued would stop verifying")
	}
}

func TestFilesAreOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data.json")
	keyPath := filepath.Join(dir, "key.json")
	store, err := OpenStore(dataPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(func(reg *tickets.Register) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dataPath, keyPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s is mode %04o, want 0600 — it holds an attraction's takings or its signing key", path, mode)
		}
	}
}

func TestABrokenDataFileIsRefusedNotIgnored(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data.json")
	if err := os.WriteFile(dataPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(dataPath, filepath.Join(dir, "key.json")); err == nil {
		t.Fatal("a corrupt data file was opened as though it were empty, which would lose the register silently")
	}
}

func TestABrokenKeyFileIsRefusedNotReplaced(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "key.json")
	if err := os.WriteFile(keyPath, []byte(`{"seed":"not base64 at all!!"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(filepath.Join(dir, "data.json"), keyPath); err == nil {
		t.Fatal("a broken key file was silently replaced with a new key, which would invalidate every ticket already issued")
	}
}

// A write that fails validation leaves both memory and the file untouched.
func TestARejectedWriteChangesNothing(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data.json")
	store, err := OpenStore(dataPath, filepath.Join(dir, "key.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(func(reg *tickets.Register) error {
		_, err := reg.OpenSlot(tickets.NewDate(2026, time.December, 20), 600, 630, 5, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var before int
	store.Read(func(reg *tickets.Register) { before = len(reg.Entries) })

	if err := store.Write(func(reg *tickets.Register) error {
		_, err := reg.OpenSlot(tickets.NewDate(2026, time.December, 20), 700, 600, 5, "")
		return err
	}); err == nil {
		t.Fatal("an invalid slot was accepted")
	}
	var after int
	store.Read(func(reg *tickets.Register) { after = len(reg.Entries) })
	if after != before {
		t.Fatalf("a rejected write left %d entries behind", after-before)
	}
}
