// Command timed-entry-ticketing-small-attractions sells timed-entry tickets at
// a small museum, heritage home, cave or viewpoint: slots with a hard capacity,
// a signed QR ticket for each party, a payment request the visitor pays from
// their own app, and a gate scan that admits once and refuses loudly the second
// time.
//
// Three things it deliberately does not do.
//
// It does not take payments. It builds a UPI link or a QR Ph code locally and
// stops there; the money goes from the visitor's app to the attraction's own
// account, and a person has to look at that account and confirm it. "Payment
// requested" and "payment confirmed" are two different states in the ledger and
// nothing automatic ever moves a ticket between them.
//
// It does not trust a QR. Every ticket is signed with the attraction's Ed25519
// key and the gate verifies the signature against the public key, so a printed
// or edited ticket does not get in.
//
// It does not sync. One binary, one JSON file, one machine, no network calls of
// any kind — no telemetry, no update check, no payment gateway, no link to any
// bank.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

const dataDefault = "./timed-entry-ticketing-small-attractions-data.json"
const keyDefault = "./timed-entry-ticketing-small-attractions-key.json"

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on; loopback only unless you deliberately change it")
	data := flag.String("data", dataDefault, "path to the local data file")
	key := flag.String("key", keyDefault, "path to the ticket-signing key file; created on first run")
	flag.Parse()

	if err := run(*addr, *data, *key); err != nil {
		log.Fatalf("timed-entry-ticketing-small-attractions: %v", err)
	}
}

func run(addr, data, key string) error {
	store, err := OpenStore(data, key)
	if err != nil {
		return err
	}

	ui, err := fs.Sub(webFiles, "web")
	if err != nil {
		return fmt.Errorf("could not open the embedded interface: %w", err)
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("could not listen on %s: %w", addr, err)
	}

	server := &http.Server{
		Handler:           NewServer(store, ui),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	chain := store.Key().Fingerprint()
	out := log.New(os.Stdout, "", 0)
	out.Printf("Timed-entry ticketing for small attractions")
	out.Printf("  open        http://%s", listener.Addr().String())
	out.Printf("  data file   %s", store.Path())
	out.Printf("  key file    %s  (fingerprint %s)", store.KeyPath(), chain)
	out.Printf("  payments    requested only — this tool never takes or checks a payment")
	out.Printf("  offline     nothing is sent anywhere; stop with Ctrl-C")

	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
