# Timed-Entry Ticketing for Small Attractions

A free, single-binary tool for a small museum, heritage home, cave, viewpoint or community-run site that sells tickets at the door: **timed slots with a capacity that cannot be oversold, a signed QR ticket for each party, a UPI or GCash payment request the visitor pays from their own phone, and a gate scan that admits once and refuses loudly the second time.**

It runs on your own machine, serves a small web interface from the binary itself, and stores everything in one local JSON file. It makes **no outbound network call of any kind**.

> **This tool requests and records payment. It does not process, take or verify it.**
> It builds a UPI link or a QR Ph code on this machine and shows it to the visitor. The money goes from their app straight into your own account, which this tool cannot see. A ticket stays **unpaid** until a person looks at your bank or wallet app and confirms it here by hand. Nothing in this program ever marks a ticket paid on its own.

## What it does

Paper tickets at a cave or a heritage home have three problems and this tool fixes exactly those three.

**Nobody knows how many people are inside.** You sell slots — 10:00 to 10:30, fifteen places — and the tool will not sell the sixteenth. The check and the issue happen inside one lock, so two people clicking at the same instant for the last place cannot both be served. There is a test that fires twenty-four concurrent requests at a slot with one place left and asserts that exactly one succeeds.

**Nobody can tell a real ticket from a photograph of one.** Every ticket is signed with the attraction's own **Ed25519** key over its number, slot, window, places and amount. The gate verifies that signature against the public key — it does not trust the contents of the QR. An edited ticket is refused as *altered*; a ticket signed by somebody else's key is refused as *signed by another key*, and the two are told apart rather than lumped together.

**A ticket gets used twice.** The admission is a ledger entry. The second scan finds it and is refused, naming the time of the first. A signature is copyable by definition; single use comes from the register, not the cryptography.

And one more, which is why the payment states are separate:

**A ticket shows as paid when no money arrived.** At a community-run attraction that is revenue straight out of the door. So `payment requested` and `payment confirmed by the operator` are two different states. Confirming is an explicit human act with a name against it and a box reading *I have looked at the attraction's own bank or wallet app and the money is there.* A ticket whose payment nobody confirmed is **refused at the gate**, loudly, naming the amount outstanding.

### What the gate actually says

Never a bare yes or no. Every refusal names its reason and what to do next, and every refusal is written to the ledger:

```
REFUSED — nobody has confirmed that this was paid for.
Ticket T-0001 is for ₱300 and ₱0 has been confirmed as received, leaving ₱300 outstanding.
A payment request is not a payment: this tool cannot see money arriving, so a person has to confirm it.
→ Take the money now, confirm it on the Tickets tab, then scan again.

ADMIT 2 — ticket T-0001, 09:00 slot.
Signature verified against this attraction's key, payment confirmed, inside the entry window.
This ticket is now spent: scanning it again will be refused.

REFUSED — this ticket has already been used.
Ticket T-0001 was admitted at 09:05 (recorded 2026-12-15T09:05:12+08:00). A ticket admits its party once.
→ A second scan of the same ticket is what a photographed or forwarded ticket looks like.
```

The other refusals, each with its own wording: *this ticket has been altered*, *signed by a different key*, *not in this register*, *the ticket and the register disagree*, *this ticket was cancelled*, *outside the ticket's entry window*, *this is not a ticket this gate can read*, and *this gate has no key to check against*.

## Who it's for

Privately and community-run small attractions and experiences in **India** and the **Philippines**: museums, heritage homes, caves, falls, viewpoints, lighthouses, gardens, workshops and guided tours — the places where one person sells the tickets, another stands at the gate, and the whole record is a paper roll and a cash box.

It suits a place that needs to cap how many people are inside at once, whether for safety, for a guide's group size, or because a cave passage is a cave passage.

## The named rules it implements

This tool implements **no statutory rate, threshold, fee, limit or discount**. There is nothing here for one to be wrong about. What it does implement is the shape of two payment formats:

| Rule the tool implements | Instrument |
| --- | --- |
| The `upi://pay` deep link, with the parameters `pa` (payee address), `pn` (payee name), `am` (amount), `cu` (currency) and `tn` (a note) | NPCI's UPI deep-linking specification |
| No `tr` or `mc` parameter is sent, because those identify a registered merchant and some apps refuse a link carrying them for an ordinary bank VPA | — |
| An EMV QR payload is two digits of field ID, two of length, then the value, closed by a CRC-16/CCITT-FALSE in field 63 | EMVCo Merchant-Presented Mode specification, which **QR Ph**, the Philippines' national QR code standard, is built on |
| A static QR Ph code is re-issued for one payment by writing the amount into field 54, setting the point-of-initiation field 01 to `12`, and recomputing the CRC | EMVCo MPM, as above |
| A Philippine mobile number is normalised to the `0917 123 4567` form people type into "Send money" | — |

**What this tool asserts about those rails, and no more, is the shape of the link or the code.** It asserts no transaction limit, no fee, no settlement time and no eligibility rule. Those are set by your own bank or e-money issuer — GCash and Maya are issuers regulated by the **Bangko Sentral ng Pilipinas**, your UPI handle is issued by your own bank or PSP — and they change. Confirm them with your own provider.

**Whether a particular bank's app honours an amount added to a static QR Ph code is up to that bank.** Test it with your own account and a one-peso ticket before you rely on it at a gate.

**No discount is implemented.** The Philippine senior citizen and person-with-disability discounts exist under their own Acts; this tool asserts no percentage, no eligibility test and no tax treatment for them, because a wrong one at a ticket counter is worse than none. If you give a discount, create a tariff for it and set the rate yourself.

### About the QR encoding

The QR encoder is in this repository — `internal/qr` — and uses nothing outside the Go standard library. It is byte mode, error-correction level M, versions 1 to 40, with the mask chosen by the standard's own penalty rules.

**It is verified against published reference data**, and the tests say which: the Reed–Solomon known vector for `HELLO WORLD` at 1-M, the level-M format words from ISO/IEC 18004 Annex C, the version information word from Annex D, the alignment-pattern positions, and the level-M data capacity table. Run `go test ./internal/qr/` to see them.

**It has not been tested against every scanner app in the world.** Reference vectors prove the bits are right; they do not prove that some particular phone's camera app will read a symbol printed small on cheap paper. Print one and scan it with the phones your visitors actually carry before you open.

## Install and run

One binary, nothing outside the Go standard library. With Go 1.25 or later:

```sh
# build it once, then run the binary anywhere
go build -o timed-entry-ticketing-small-attractions .
./timed-entry-ticketing-small-attractions

# or run it straight from the source directory
go run .

# choose a different port, data file or key file
./timed-entry-ticketing-small-attractions -addr 127.0.0.1:8137 -data ~/tickets.json -key ~/tickets-key.json
```

Then open <http://127.0.0.1:8080/>. It binds to the loopback address, so it is not reachable from your network unless you deliberately change `-addr`.

| Flag | Default | Meaning |
| --- | --- | --- |
| `-addr` | `127.0.0.1:8080` | Address to listen on. Loopback only. |
| `-data` | `./timed-entry-ticketing-small-attractions-data.json` | The register: slots, tickets, payments, admissions. |
| `-key` | `./timed-entry-ticketing-small-attractions-key.json` | The ticket-signing key. Created on first run. |

Run the tests with `go test ./...`. The concurrency test is worth running with `go test -race ./...` too.

**Setting up:** open **Settings**, name the attraction, choose India or the Philippines, put in your UPI address or your GCash number or your static QR Ph code, and add your own tariffs — this tool ships no prices. Then open **Slots** and lay out a day: open at nine, close at five, a party every half hour, fifteen places each.

## Where your data is stored

Two files, both written with owner-only permissions (`0600`) and both written atomically — to a temporary file in the same directory, then renamed into place — so an interrupted write cannot corrupt what you already had.

- **The register**, at the path given by `-data`. Slots, tickets, payment requests, confirmations, refunds, voids, admissions and refusals. Back it up by copying that one file.
- **The signing key**, at the path given by `-key`. The private half of the attraction's Ed25519 key. **Anybody who has this file can issue tickets your gate will accept.** Keep it on this machine, back it up somewhere only you can read, and never put it in a repository. Both files are in `.gitignore`.

**Replacing the key file invalidates every ticket already issued.** They will be refused at the gate as *signed by another key*, which is what the message says and why it says it.

Names are stored locally and are never put in a ticket's QR or its signed payload, so a ticket dropped in a car park does not tell the finder who bought it. The ticket number appears in a downloaded filename; the holder's name never does.

Nothing leaves your machine. The interface is embedded in the binary, the tool binds to loopback, and it makes **no outbound network call of any kind** — no account, no telemetry, no analytics, no update check, no third-party script or font, no payment gateway and no connection to any bank.

## The register is append-only

There is no edit path and no delete path in this tool. A correction is a **new entry** naming the one it supersedes, and both stay visible:

- a **refund** is a reversing entry against a confirmed payment, never a change to it;
- a **void** cancels a ticket and returns its places to the slot, and leaves any money already confirmed on it recorded — refund that separately, so the money and the place are two visible acts;
- a **slot revision** supersedes the entry that last defined the slot. A slot's window is not revisable at all: tickets already issued carry the window they were signed with.

**Every total is derived by replaying the entries.** Places taken in a slot, money confirmed for a day, what a visitor still owes — all of them are sums over the ledger, recomputed each time you look. There is no stored running total anywhere, so there is nothing that can drift away from the entries it was supposed to summarise.

Each entry carries the SHA-256 of the entry before it, under a version tag, so the entries form a chain. **Check the chain** under the Ledger tab re-walks it and names the entry where it breaks.

> **What the chain proves:** no entry has been altered, reordered, removed from the middle or inserted into the middle since this tool wrote it.
> **What it does not prove:** anyone holding the file can delete entries from the end, or rewrite the whole file and compute a consistent chain. It says nothing about whether a confirmed payment really arrived. It detects an edit, in the middle, by somebody who did not recompute the chain — which is the common case, and all it is for.

## Money

Integer minor units throughout — **paise** in India, **centavos** in the Philippines — with the unit in the field name (`dueMinor`, `amountMinor`, `priceMinor`) and the currency named in the interface. No currency figure in this tool is ever a binary floating-point number.

**Rounding: there is none, anywhere.** Every amount is a sum of integer products — a tariff price times a whole number of heads. No division, no percentage and no average is applied to money, so no rounding mode can arise. An amount typed with more than two decimal places is **refused rather than rounded**, because an amount is something you typed and it should mean what it says. `TestNoRoundingAnywhere` pins that.

A tariff's price is copied onto a ticket when it is issued, so changing a price later never changes what an already-issued ticket says it cost. A ticket is a receipt.

## Scope and accuracy

**This tool does not take payments.** Said once more because it is the thing that costs money if it is misunderstood: it produces a request, and only a person who has seen the money in their own account can confirm it. There is no webhook, no polling, no gateway and no code path anywhere in this program that confirms a payment without somebody filling in the form.

**One running instance enforces a slot's capacity and cannot oversell it.** The guard is a mutex inside one process, held across the whole check-and-issue. **Two instances pointed at the same data file would both sell the last place**, because neither can see the other's lock and the second save would overwrite the first. Run one instance per attraction; if you need a second counter, point its browser at the first one's address.

**A ticket's signature proves two things only**: the ticket was issued by whoever holds this attraction's private key, and nothing in it has been altered. It does **not** prove the ticket was paid for — that is the register's job — and it does **not** prove the ticket has not already been used, because a photograph of a valid ticket carries a valid signature. That is why a correctly signed ticket with no record in this register is refused rather than admitted: without a record there is no payment state and no spend state, so it cannot be told from one already used.

**The entry-window grace is yours, not a rule.** Ten minutes before and fifteen after are this tool's own convention; no authority publishes an entry-window grace for a museum. Set them to what your gate actually does, or to zero.

**It is a ticketing tool, not an accounting system, a booking site or a payment service.** It takes no bookings over the internet, issues no refunds itself, files nothing, and is connected to no bank or government system. It knows only what you typed in.

This tool is part of **Open MSME** — free, open-source software for micro and small businesses in India and the Philippines. <https://sreenivas-sadhu-prabhakara.github.io/openmsme/>

MIT licensed.
