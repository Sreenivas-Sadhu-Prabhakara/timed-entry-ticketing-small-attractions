/* Timed-entry ticketing — the counter, the gate and the register.
   No dependencies. Everything is fetched from /api on this same origin; the
   page makes no outbound request of any kind.

   Money is handled here exactly as it is in the Go: integer minor units in,
   integer minor units out, formatted for display only. Nothing on this page
   does arithmetic on a formatted string. */
(function () {
  "use strict";

  var state = null;        // /api/state
  var slotsCache = [];     // the slots behind the current day
  var currentTicket = null;

  // ---------- plumbing ----------

  function $(id) { return document.getElementById(id); }

  function flash(message, level) {
    var el = $("flash");
    el.textContent = message;
    el.hidden = !message;
    if (level) { el.setAttribute("data-level", level); } else { el.removeAttribute("data-level"); }
    if (message) { el.scrollIntoView({ block: "nearest" }); }
  }

  function api(method, path, body) {
    var options = { method: method, headers: { "Accept": "application/json" } };
    if (body !== undefined) {
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    return fetch(path, options).then(function (response) {
      var type = response.headers.get("content-type") || "";
      if (type.indexOf("application/json") < 0) {
        return response.text().then(function (text) {
          throw new Error(text.slice(0, 200) || ("the tool answered with " + response.status));
        });
      }
      return response.json().then(function (data) {
        if (!response.ok) { throw new Error(data.error || ("the tool answered with " + response.status)); }
        return data;
      });
    });
  }

  function text(tag, value, className) {
    var el = document.createElement(tag);
    el.textContent = value === null || value === undefined ? "" : String(value);
    if (className) { el.className = className; }
    return el;
  }

  function clear(el) { while (el.firstChild) { el.removeChild(el.firstChild); } }

  // option() always sets an explicit value. An <option> with no value submits
  // its own label text, which is how a placeholder reading "— none —" ends up
  // in a register.
  function option(value, label) {
    var el = document.createElement("option");
    el.value = value;
    el.textContent = label;
    return el;
  }

  function isoToday() { return state ? state.today : ""; }

  function group(whole) {
    if (!state || state.attraction.market !== "IN") {
      return whole.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
    }
    if (whole.length <= 3) { return whole; }
    var head = whole.slice(0, -3), tail = whole.slice(-3);
    return head.replace(/\B(?=(\d{2})+(?!\d))/g, ",") + "," + tail;
  }

  // money mirrors tickets.Format: integer minor units, grouped, with the
  // ".00" dropped on a whole amount.
  function money(minor) {
    if (minor === null || minor === undefined) { return "—"; }
    var sign = minor < 0 ? "-" : "";
    var abs = Math.abs(minor);
    var symbol = state ? state.symbol : "";
    var whole = group(String(Math.floor(abs / 100)));
    var frac = abs % 100;
    return sign + symbol + whole + (frac === 0 ? "" : "." + String(frac).padStart(2, "0"));
  }

  // parseMinor mirrors tickets.ParseMinor: more than two decimals is refused,
  // never rounded.
  function parseMinor(raw) {
    var cleaned = String(raw || "").replace(/,/g, "").trim();
    if (!cleaned) { throw new Error("an amount is required"); }
    if (!/^\d*(\.\d{1,2})?$/.test(cleaned) || cleaned === ".") {
      throw new Error("“" + raw + "”: use a number with at most two decimal places — this tool rounds nothing");
    }
    var parts = cleaned.split(".");
    var whole = parseInt(parts[0] || "0", 10);
    var frac = (parts[1] || "").padEnd(2, "0");
    return whole * 100 + parseInt(frac, 10);
  }

  // ---------- tabs ----------

  var tabs = Array.prototype.slice.call(document.querySelectorAll("[data-tab]"));
  tabs.forEach(function (button) {
    button.addEventListener("click", function () {
      tabs.forEach(function (other) {
        var on = other === button;
        other.setAttribute("aria-pressed", on ? "true" : "false");
        $("panel-" + other.getAttribute("data-tab")).hidden = !on;
      });
      flash("");
      var tab = button.getAttribute("data-tab");
      if (tab === "slots") { loadSlots(); }
      if (tab === "tickets") { loadTickets(); }
      if (tab === "ledger") { loadLedger(); }
      if (tab === "gate") { loadGateLog(); }
    });
  });

  // ---------- state ----------

  function loadState() {
    return api("GET", "/api/state").then(function (data) {
      state = data;
      // Only the file's name in the bar — the whole path is long enough to
      // push the rest of the header off a phone. It is on hover and in full
      // under Settings.
      $("data-file").textContent = data.dataFile.split("/").pop();
      $("data-file").title = data.dataFile;
      $("standing").innerHTML = "";
      $("standing").appendChild(text("strong", "This tool does not take payments. "));
      $("standing").appendChild(document.createTextNode(data.paymentWarning));
      paintChain(data.chain);
      paintSettings();
      paintRails();
      paintParty();
      paintTariffs();
      return data;
    });
  }

  function paintChain(chain) {
    var el = $("chain-alarm");
    if (!chain || chain.ok) { el.hidden = true; return; }
    clear(el);
    el.appendChild(text("strong", "THE LEDGER DOES NOT CHECK OUT. "));
    el.appendChild(document.createTextNode(chain.detail + " Until you know why, treat every figure in this tool as unreliable and check tickets against your own paper record."));
    el.hidden = false;
  }

  // ---------- sell ----------

  function slotLabel(slot) {
    var state = slot.closed ? " · closed" : "";
    return slot.start + "–" + slot.end + "  (" + (slot.capacity - slot.taken) + " of " + slot.capacity + " free)" + state;
  }

  function loadSellSlots() {
    var day = $("sell-date").value;
    var select = $("sell-slot");
    return api("GET", "/api/slots?date=" + encodeURIComponent(day)).then(function (data) {
      slotsCache = data.slots || [];
      clear(select);
      var usable = slotsCache.filter(function (slot) { return !slot.closed && slot.capacity > slot.taken; });
      if (!usable.length) {
        select.appendChild(option("", slotsCache.length ? "— every slot on this day is full or closed —" : "— no slots on this day —"));
      } else {
        usable.forEach(function (slot) { select.appendChild(option(slot.id, slotLabel(slot))); });
      }
      paintTotal();
    });
  }

  function paintParty() {
    var host = $("sell-party");
    clear(host);
    if (!state || !state.tariffs.length) {
      host.appendChild(text("p", "No tariffs yet. Add one under Settings — this tool ships no prices.", "empty"));
      return;
    }
    state.tariffs.forEach(function (tariff) {
      var row = document.createElement("div");
      row.className = "party";
      var left = document.createElement("div");
      left.className = "field";
      var label = document.createElement("label");
      label.setAttribute("for", "count-" + tariff.code);
      label.textContent = tariff.label;
      var hint = text("span", " " + money(tariff.priceMinor) + " each", "hint");
      label.appendChild(hint);
      left.appendChild(label);
      if (tariff.note) { left.appendChild(text("div", tariff.note, "hint")); }
      var right = document.createElement("div");
      right.className = "field";
      var spacer = document.createElement("label");
      spacer.innerHTML = "&nbsp;";
      right.appendChild(spacer);
      var box = document.createElement("div");
      box.className = "inp";
      var input = document.createElement("input");
      input.type = "number";
      input.min = "0";
      input.max = "200";
      input.step = "1";
      input.value = "0";
      input.id = "count-" + tariff.code;
      input.setAttribute("data-tariff", tariff.code);
      input.addEventListener("input", paintTotal);
      box.appendChild(input);
      right.appendChild(box);
      row.appendChild(left);
      row.appendChild(right);
      host.appendChild(row);
    });
  }

  function partyFromForm() {
    var lines = [];
    Array.prototype.slice.call(document.querySelectorAll("[data-tariff]")).forEach(function (input) {
      var count = parseInt(input.value, 10);
      if (count > 0) { lines.push({ tariffCode: input.getAttribute("data-tariff"), count: count }); }
    });
    return lines;
  }

  function paintTotal() {
    if (!state) { return; }
    var lines = partyFromForm();
    var total = 0, heads = 0, parts = [];
    lines.forEach(function (line) {
      var tariff = state.tariffs.filter(function (t) { return t.code === line.tariffCode; })[0];
      if (!tariff) { return; }
      total += tariff.priceMinor * line.count;
      heads += line.count;
      parts.push(line.count + " × " + tariff.label + " at " + money(tariff.priceMinor));
    });
    $("sell-total").textContent = heads ? money(total) : "—";
    $("sell-breakdown").textContent = heads
      ? parts.join("  ·  ") + "  —  " + heads + " place" + (heads === 1 ? "" : "s") + ", payment not yet requested"
      : "Pick a slot and a party.";
  }

  function paintRails() {
    var select = $("sell-rail");
    clear(select);
    (state.rails || []).forEach(function (rail) {
      var label = rail.label + (rail.ready ? "" : " — " + rail.why);
      var el = option(rail.code, label);
      el.disabled = !rail.ready;
      select.appendChild(el);
    });
  }

  function issue() {
    var slotID = $("sell-slot").value;
    if (!slotID) { flash("Pick a slot with places left.", "bad"); return; }
    var party = partyFromForm();
    if (!party.length) { flash("Nobody is on this ticket yet.", "bad"); return; }
    api("POST", "/api/ticket", {
      slotId: slotID,
      holder: $("sell-holder").value,
      party: party,
      rail: $("sell-rail").value
    }).then(function (data) {
      if (data.warning) { flash(data.warning, "bad"); } else { flash("Ticket " + data.issued.ticket.id + " issued. It is NOT paid for yet.", "ok"); }
      paintIssued(data.issued);
      return Promise.all([loadState(), loadSellSlots()]);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function paintIssued(issued) {
    var host = $("sell-result");
    clear(host);
    if (!issued) { return; }
    var wrap = document.createElement("div");
    wrap.className = "issued";

    // the ticket
    var ticketCard = document.createElement("div");
    ticketCard.className = "codecard";
    ticketCard.appendChild(text("h3", "Ticket " + issued.ticket.id));
    ticketCard.appendChild(text("div", issued.slot.date + " · entry " + issued.slot.start + "–" + issued.slot.end
      + " · " + issued.ticket.places + " place" + (issued.ticket.places === 1 ? "" : "s"), "hint"));
    var stamp = text("span", issued.ticket.dueMinor === 0 ? "FREE ADMISSION" : "PAYMENT REQUESTED — NOT PAID",
      "stamp " + (issued.ticket.dueMinor === 0 ? "paid" : "unpaid"));
    ticketCard.appendChild(stamp);
    var img = document.createElement("img");
    img.className = "qr";
    img.alt = "QR code for ticket " + issued.ticket.id;
    img.src = "/api/ticket.svg?id=" + encodeURIComponent(issued.ticket.id);
    ticketCard.appendChild(img);
    ticketCard.appendChild(text("div", issued.codeText, "mono"));
    var row = document.createElement("div");
    row.className = "btnrow";
    var png = document.createElement("a");
    png.className = "btn ghost small";
    png.href = "/api/ticket.png?id=" + encodeURIComponent(issued.ticket.id);
    png.textContent = "Save as PNG";
    row.appendChild(png);
    var printer = document.createElement("button");
    printer.type = "button";
    printer.className = "btn ghost small";
    printer.textContent = "Print";
    printer.addEventListener("click", function () { window.print(); });
    row.appendChild(printer);
    ticketCard.appendChild(row);
    wrap.appendChild(ticketCard);

    // the payment request
    var payCard = document.createElement("div");
    payCard.className = "codecard";
    payCard.appendChild(text("h3", "Payment request"));
    if (!issued.payment) {
      payCard.appendChild(text("p", "No payment request could be prepared. Take the money another way and confirm it on the Tickets tab.", "hint"));
    } else {
      payCard.appendChild(text("div", issued.payment.railLabel + " · " + issued.payment.amount, "hint"));
      if (issued.payment.payload) {
        var payImg = document.createElement("img");
        payImg.className = "qr";
        payImg.alt = "Payment QR code";
        payImg.src = "/api/pay.svg?id=" + encodeURIComponent(issued.ticket.id) + "&rail=" + encodeURIComponent(issued.payment.rail);
        payCard.appendChild(payImg);
      }
      payCard.appendChild(text("p", issued.payment.instruction, "hint"));
      if (issued.payment.link) {
        var link = document.createElement("a");
        link.href = issued.payment.link;
        link.textContent = "Open in a payment app on this device";
        link.className = "hint";
        payCard.appendChild(link);
      }
      payCard.appendChild(text("p", issued.payment.warning, "hint"));
    }
    wrap.appendChild(payCard);
    host.appendChild(wrap);
  }

  // ---------- gate ----------

  function scan() {
    var code = $("scan-input").value;
    if (!code.trim()) { flash("Paste or type the ticket code first.", "bad"); return; }
    api("POST", "/api/scan", { code: code, on: $("scan-on").value, at: $("scan-at").value })
      .then(function (result) {
        paintVerdict(result);
        return Promise.all([loadState(), loadGateLog()]);
      }).catch(function (err) { flash(err.message, "bad"); });
  }

  function paintVerdict(result) {
    var host = $("scan-verdict");
    clear(host);
    var panel = document.createElement("div");
    panel.className = "verdict " + (result.ok ? "ok" : "no");
    panel.appendChild(text("p", result.headline, "head"));
    panel.appendChild(text("p", result.detail, "why"));
    if (result.action) { panel.appendChild(text("p", result.action, "do")); }
    var parts = ["outcome: " + result.outcome];
    if (result.ticket) {
      parts.push("ticket " + result.ticket.id);
      parts.push("places " + result.ticket.places);
      if (result.ticket.holder) { parts.push("named " + result.ticket.holder); }
    }
    if (result.window) { parts.push("ticket window " + result.window); }
    parts.push("recorded as ledger entry " + result.entrySeq);
    panel.appendChild(text("p", parts.join("  ·  "), "code"));
    host.appendChild(panel);
  }

  function loadGateLog() {
    return api("GET", "/api/ledger?limit=400").then(function (data) {
      var body = $("gate-log").tBodies[0];
      clear(body);
      var rows = (data.entries || []).filter(function (e) {
        return e.kind === "admitted" || e.kind === "admission-refused";
      });
      rows.slice(0, 60).forEach(function (e) {
        var tr = document.createElement("tr");
        tr.className = e.kind === "admitted" ? "admitted" : "refused";
        tr.appendChild(text("td", e.seq));
        tr.appendChild(text("td", (e.occurredOn || "") + " " + (e.scanAt || "")));
        tr.appendChild(text("td", e.ticketId || "—"));
        var td = document.createElement("td");
        td.className = "k";
        td.textContent = e.outcome || e.kind;
        if (e.note) { td.appendChild(text("span", e.note, "sub2")); }
        tr.appendChild(td);
        body.appendChild(tr);
      });
      $("gate-log-empty").hidden = rows.length > 0;
    });
  }

  // ---------- slots ----------

  function loadSlots() {
    var day = $("slots-date").value;
    return api("GET", "/api/slots?date=" + encodeURIComponent(day)).then(function (data) {
      var body = $("slots-table").tBodies[0];
      clear(body);
      (data.slots || []).forEach(function (slot) {
        var free = slot.capacity - slot.taken;
        var tr = document.createElement("tr");
        tr.appendChild(text("td", slot.date));
        tr.appendChild(text("td", slot.start + "–" + slot.end + (slot.note ? " · " + slot.note : "")));
        tr.appendChild(text("td", slot.capacity, "num"));
        tr.appendChild(text("td", slot.taken, "num"));
        tr.appendChild(text("td", free, "num"));
        var fill = document.createElement("td");
        var bar = document.createElement("meter");
        bar.className = "fill";
        bar.max = slot.capacity;
        bar.value = slot.taken;
        bar.setAttribute("aria-label", slot.taken + " of " + slot.capacity + " places taken");
        bar.textContent = slot.taken + "/" + slot.capacity;
        fill.appendChild(bar);
        tr.appendChild(fill);
        tr.appendChild(text("td", slot.admitted, "num"));
        var stateCell = document.createElement("td");
        if (slot.closed) { stateCell.appendChild(text("span", "closed", "chip closed")); }
        else if (free <= 0) { stateCell.appendChild(text("span", "full", "chip full")); }
        else { stateCell.appendChild(text("span", "selling", "chip admissible")); }
        tr.appendChild(stateCell);
        var actions = document.createElement("td");
        if (!slot.closed) {
          var close = document.createElement("button");
          close.type = "button";
          close.className = "btn ghost small";
          close.textContent = "Stop selling";
          close.addEventListener("click", function () {
            api("POST", "/api/slot/close", { slotId: slot.id }).then(function () {
              flash("Slot " + slot.id + " is closed. Tickets already issued against it still get in.", "ok");
              return Promise.all([loadSlots(), loadSellSlots()]);
            }).catch(function (err) { flash(err.message, "bad"); });
          });
          actions.appendChild(close);
        }
        tr.appendChild(actions);
        body.appendChild(tr);
      });
      $("slots-empty").hidden = (data.slots || []).length > 0;
    });
  }

  function openDay() {
    api("POST", "/api/slot/day", {
      date: $("day-date").value,
      from: $("day-from").value,
      to: $("day-to").value,
      everyMinutes: parseInt($("day-every").value, 10),
      lengthMinutes: parseInt($("day-length").value, 10),
      capacity: parseInt($("day-capacity").value, 10),
      note: $("day-note").value
    }).then(function (data) {
      var message = data.opened.length + " slot" + (data.opened.length === 1 ? "" : "s") + " opened.";
      if (data.skipped.length) { message += " Skipped: " + data.skipped.join("; "); }
      flash(message, data.skipped.length ? "bad" : "ok");
      return Promise.all([loadSlots(), loadSellSlots()]);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function openSlot() {
    api("POST", "/api/slot", {
      date: $("slot-date").value,
      start: $("slot-start").value,
      end: $("slot-end").value,
      capacity: parseInt($("slot-capacity").value, 10),
      note: $("slot-note").value
    }).then(function (slot) {
      flash("Slot " + slot.id + " opened with " + slot.capacity + " places.", "ok");
      return Promise.all([loadSlots(), loadSellSlots()]);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  // ---------- tickets ----------

  function loadTickets() {
    var day = $("tickets-date").value;
    var slot = $("tickets-slot").value;
    var query = "?date=" + encodeURIComponent(day) + "&slot=" + encodeURIComponent(slot);
    $("csv-link").href = "/api/register.csv?date=" + encodeURIComponent(day);
    return api("GET", "/api/slots?date=" + encodeURIComponent(day)).then(function (slotData) {
      var select = $("tickets-slot");
      var chosen = select.value;
      clear(select);
      select.appendChild(option("", "— every slot —"));
      (slotData.slots || []).forEach(function (s) { select.appendChild(option(s.id, s.date + " " + s.start)); });
      select.value = chosen;
      return api("GET", "/api/tickets" + query);
    }).then(function (data) {
      paintTakings(data.takings);
      var body = $("tickets-table").tBodies[0];
      clear(body);
      (data.tickets || []).forEach(function (t) {
        var tr = document.createElement("tr");
        var idCell = document.createElement("td");
        idCell.appendChild(text("span", t.id, "k"));
        if (t.holder) { idCell.appendChild(text("span", t.holder, "sub2")); }
        tr.appendChild(idCell);
        tr.appendChild(text("td", t.slotId));
        tr.appendChild(text("td", t.places, "num"));
        var statusCell = document.createElement("td");
        var status = statusOf(t);
        statusCell.appendChild(text("span", status, "chip " + status));
        if (t.refusedScans) { statusCell.appendChild(text("span", t.refusedScans + " refused scan(s)", "sub2")); }
        tr.appendChild(statusCell);
        tr.appendChild(text("td", money(t.dueMinor), "num"));
        tr.appendChild(text("td", money(t.confirmedMinor - t.reversedMinor), "num"));
        tr.appendChild(text("td", money(t.dueMinor - (t.confirmedMinor - t.reversedMinor)), "num"));
        var actions = document.createElement("td");
        var open = document.createElement("button");
        open.type = "button";
        open.className = "btn ghost small";
        open.textContent = "Open";
        open.addEventListener("click", function () { openTicket(t.id); });
        actions.appendChild(open);
        tr.appendChild(actions);
        body.appendChild(tr);
      });
      $("tickets-empty").hidden = (data.tickets || []).length > 0;
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  // statusOf mirrors TicketState.Status in the Go: derived, never stored.
  function statusOf(t) {
    if (t.voided) { return "voided"; }
    if (t.admitted) { return "admitted"; }
    if ((t.confirmedMinor - t.reversedMinor) >= t.dueMinor) { return "admissible"; }
    return "awaiting-payment";
  }

  function paintTakings(takings) {
    var host = $("takings");
    clear(host);
    if (!takings) { return; }
    var cells = [
      ["grey", takings.tickets, "tickets"],
      ["grey", takings.places, "places held"],
      ["red", takings.awaitingPayment, "awaiting payment"],
      ["green", takings.admissible, "paid, not in yet"],
      ["grey", takings.admitted, "admitted"],
      ["grey", takings.voided, "voided"],
      ["green", money(takings.netMinor), "confirmed, net of refunds"],
      ["red", money(takings.outstandingMinor), "outstanding"]
    ];
    cells.forEach(function (cell) {
      var box = document.createElement("div");
      box.className = "c " + cell[0];
      box.appendChild(text("div", cell[1], "n"));
      box.appendChild(text("div", cell[2], "l"));
      host.appendChild(box);
    });
  }

  function openTicket(id) {
    api("GET", "/api/ticket?id=" + encodeURIComponent(id)).then(function (data) {
      currentTicket = data;
      paintTicketDetail(data);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function paintTicketDetail(data) {
    var host = $("ticket-detail");
    clear(host);
    var t = data.ticket;
    var outstanding = t.dueMinor - (t.confirmedMinor - t.reversedMinor);

    host.appendChild(text("h3", "Ticket " + t.id, "sub"));
    var summary = [
      t.slotId,
      t.places + " place" + (t.places === 1 ? "" : "s"),
      "due " + money(t.dueMinor),
      "confirmed " + money(t.confirmedMinor),
      "reversed " + money(t.reversedMinor),
      "outstanding " + money(outstanding),
      "status " + statusOf(t)
    ];
    if (t.holder) { summary.push("named " + t.holder); }
    host.appendChild(text("p", summary.join("  ·  "), "hint"));
    host.appendChild(text("p", "Issued (recorded) " + t.issuedAt + (t.admittedAt ? " · admitted (recorded) " + t.admittedAt : ""), "hint"));

    var wrap = document.createElement("div");
    wrap.className = "issued";

    // reprint
    var codeCard = document.createElement("div");
    codeCard.className = "codecard";
    codeCard.appendChild(text("h3", "Reprint"));
    codeCard.appendChild(text("p", "The same ticket, not a second one: the code is derived from the register and the key, so it never changes.", "hint"));
    var img = document.createElement("img");
    img.className = "qr";
    img.alt = "QR code for ticket " + t.id;
    img.src = "/api/ticket.svg?id=" + encodeURIComponent(t.id);
    codeCard.appendChild(img);
    codeCard.appendChild(text("div", data.codeText, "mono"));
    wrap.appendChild(codeCard);

    // acts
    var actCard = document.createElement("div");
    actCard.className = "codecard";
    if (t.voided) {
      actCard.appendChild(text("h3", "Voided"));
      actCard.appendChild(text("p", "Reason recorded: " + (t.voidReason || "—") + ". A voided ticket is never un-voided; issue a new one.", "hint"));
    } else if (outstanding > 0) {
      actCard.appendChild(text("h3", "Confirm the money arrived"));
      actCard.appendChild(text("p", "This tool cannot see your bank or wallet. Confirming is you saying you have looked and the money is there.", "hint"));
      actCard.appendChild(field("confirm-amount", "Amount that actually arrived", "text", money(outstanding).replace(/[^\d.]/g, "")));
      actCard.appendChild(railField("confirm-rail"));
      actCard.appendChild(field("confirm-ref", "Reference you can find again", "text", ""));
      actCard.appendChild(field("confirm-by", "Who is confirming it", "text", ""));
      actCard.appendChild(field("confirm-on", "The day it arrived", "date", isoToday()));
      var seenWrap = document.createElement("label");
      seenWrap.className = "seen";
      var seen = document.createElement("input");
      seen.type = "checkbox";
      seen.id = "confirm-seen";
      seenWrap.appendChild(seen);
      seenWrap.appendChild(document.createTextNode(" I have looked at this attraction's own bank or wallet app and the money is there."));
      actCard.appendChild(seenWrap);
      var confirmRow = document.createElement("div");
      confirmRow.className = "btnrow";
      var confirmBtn = document.createElement("button");
      confirmBtn.type = "button";
      confirmBtn.className = "btn primary";
      confirmBtn.textContent = "Record the payment";
      confirmBtn.addEventListener("click", function () { confirmPayment(t.id); });
      confirmRow.appendChild(confirmBtn);
      actCard.appendChild(confirmRow);
    } else {
      actCard.appendChild(text("h3", t.dueMinor === 0 ? "Nothing was due" : "Paid in full"));
      actCard.appendChild(text("p", t.dueMinor === 0
        ? "This is a free admission. No money was ever due on it, and none has been recorded."
        : money(t.confirmedMinor - t.reversedMinor) + " confirmed as received by " + (t.method || "—") + ".", "hint"));
    }

    var tail = document.createElement("div");
    tail.className = "btnrow";
    if (t.confirmations > 0 && (t.confirmedMinor - t.reversedMinor) > 0) {
      var refund = document.createElement("button");
      refund.type = "button";
      refund.className = "btn danger small";
      refund.textContent = "Refund";
      refund.addEventListener("click", function () { refundTicket(t); });
      tail.appendChild(refund);
    }
    if (!t.voided && !t.admitted) {
      var voidBtn = document.createElement("button");
      voidBtn.type = "button";
      voidBtn.className = "btn danger small";
      voidBtn.textContent = "Void and give the place back";
      voidBtn.addEventListener("click", function () { voidTicket(t); });
      tail.appendChild(voidBtn);
    }
    actCard.appendChild(tail);
    wrap.appendChild(actCard);
    host.appendChild(wrap);
    host.scrollIntoView({ block: "nearest" });
  }

  function field(id, label, type, value) {
    var wrap = document.createElement("div");
    wrap.className = "field";
    var el = document.createElement("label");
    el.setAttribute("for", id);
    el.textContent = label;
    wrap.appendChild(el);
    var box = document.createElement("div");
    box.className = "inp";
    var input = document.createElement("input");
    input.type = type;
    input.id = id;
    input.value = value || "";
    box.appendChild(input);
    wrap.appendChild(box);
    return wrap;
  }

  function railField(id) {
    var wrap = document.createElement("div");
    wrap.className = "field";
    var label = document.createElement("label");
    label.setAttribute("for", id);
    label.textContent = "How it arrived";
    wrap.appendChild(label);
    var select = document.createElement("select");
    select.id = id;
    (state.rails || []).forEach(function (rail) { select.appendChild(option(rail.code, rail.label)); });
    wrap.appendChild(select);
    return wrap;
  }

  function confirmPayment(id) {
    var amount;
    try { amount = parseMinor($("confirm-amount").value); }
    catch (err) { flash(err.message, "bad"); return; }
    api("POST", "/api/payment/confirm", {
      ticketId: id,
      amountMinor: amount,
      rail: $("confirm-rail").value,
      reference: $("confirm-ref").value,
      confirmedBy: $("confirm-by").value,
      occurredOn: $("confirm-on").value,
      note: "",
      seen: $("confirm-seen").checked
    }).then(function () {
      flash("Recorded. Ticket " + id + " is now admissible at the gate.", "ok");
      return Promise.all([loadState(), loadTickets()]).then(function () { openTicket(id); });
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function refundTicket(t) {
    var net = t.confirmedMinor - t.reversedMinor;
    var raw = window.prompt("Refund how much? Up to " + money(net) + ". This is recorded as a new reversing entry; the original payment is not changed.",
      money(net).replace(/[^\d.]/g, ""));
    if (raw === null) { return; }
    var reason = window.prompt("Why is it being refunded? This is the only record of the reason.");
    if (reason === null) { return; }
    var by = window.prompt("Who is making the refund?");
    if (by === null) { return; }
    var amount;
    try { amount = parseMinor(raw); }
    catch (err) { flash(err.message, "bad"); return; }
    api("POST", "/api/payment/reverse", {
      ticketId: t.id, amountMinor: amount, reason: reason, by: by, occurredOn: isoToday()
    }).then(function () {
      flash("Refund of " + money(amount) + " recorded against ticket " + t.id + ". The money itself is yours to send.", "ok");
      return Promise.all([loadState(), loadTickets()]).then(function () { openTicket(t.id); });
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function voidTicket(t) {
    var reason = window.prompt("Why is ticket " + t.id + " being voided? Its " + t.places + " place(s) go back to the slot.");
    if (reason === null) { return; }
    var by = window.prompt("Who is voiding it?") || "";
    api("POST", "/api/ticket/void", { ticketId: t.id, reason: reason, by: by }).then(function () {
      flash("Ticket " + t.id + " voided. Any money already confirmed on it stays recorded — refund it separately.", "ok");
      return Promise.all([loadState(), loadTickets(), loadSellSlots()]).then(function () { openTicket(t.id); });
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  // ---------- settings ----------

  function paintSettings() {
    var a = state.attraction;
    $("set-name").value = a.name || "";
    $("set-market").value = a.market;
    $("set-place").value = a.place || "";
    $("set-upi").value = a.upiVpa || "";
    $("set-qrph").value = a.qrPhPayload || "";
    $("set-wallet").value = a.walletNumber || "";
    $("set-grace-before").value = a.graceBeforeMinutes;
    $("set-grace-after").value = a.graceAfterMinutes;
    $("field-upi").hidden = a.market !== "IN";
    $("field-qrph").hidden = a.market !== "PH";
    $("field-wallet").hidden = a.market !== "PH";
    $("tariff-price-hint").textContent = "in " + state.currency + ", e.g. 80 or 80.50 — held as whole " + state.minorName;
    var key = $("key-line");
    clear(key);
    key.appendChild(text("div", "fingerprint  " + state.keyFingerprint));
    key.appendChild(text("div", "public key   " + state.publicKey));
    key.appendChild(text("div", "key file     " + state.keyFile));
    key.appendChild(text("div", "data file    " + state.dataFile));
  }

  function saveSettings() {
    api("PUT", "/api/settings", {
      name: $("set-name").value,
      market: $("set-market").value,
      place: $("set-place").value,
      upiVpa: $("set-upi").value,
      qrPhPayload: $("set-qrph").value,
      walletNumber: $("set-wallet").value,
      graceBeforeMinutes: parseInt($("set-grace-before").value, 10),
      graceAfterMinutes: parseInt($("set-grace-after").value, 10)
    }).then(function (data) {
      state = data;
      paintSettings();
      paintRails();
      paintParty();
      paintTariffs();
      paintChain(data.chain);
      flash("Settings saved.", "ok");
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function paintTariffs() {
    var body = $("tariff-table").tBodies[0];
    clear(body);
    state.tariffs.forEach(function (tariff) {
      var tr = document.createElement("tr");
      tr.appendChild(text("td", tariff.code));
      tr.appendChild(text("td", tariff.label));
      tr.appendChild(text("td", money(tariff.priceMinor), "num"));
      tr.appendChild(text("td", tariff.note || ""));
      var actions = document.createElement("td");
      var remove = document.createElement("button");
      remove.type = "button";
      remove.className = "btn ghost small";
      remove.textContent = "Remove";
      remove.addEventListener("click", function () {
        api("DELETE", "/api/tariff?code=" + encodeURIComponent(tariff.code)).then(function (data) {
          state = data;
          paintTariffs();
          paintParty();
          flash("Tariff " + tariff.code + " removed. Tickets already sold at it keep their own copy of the price.", "ok");
        }).catch(function (err) { flash(err.message, "bad"); });
      });
      actions.appendChild(remove);
      tr.appendChild(actions);
      body.appendChild(tr);
    });
  }

  function saveTariff() {
    var price;
    try { price = parseMinor($("tariff-price").value); }
    catch (err) { flash(err.message, "bad"); return; }
    api("PUT", "/api/tariff", {
      code: $("tariff-code").value,
      label: $("tariff-label").value,
      priceMinor: price,
      note: $("tariff-note").value
    }).then(function (data) {
      state = data;
      paintTariffs();
      paintParty();
      $("tariff-code").value = "";
      $("tariff-label").value = "";
      $("tariff-price").value = "";
      $("tariff-note").value = "";
      flash("Tariff saved.", "ok");
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  // ---------- ledger ----------

  function loadLedger() {
    return api("GET", "/api/ledger?limit=400").then(function (data) {
      var body = $("ledger-table").tBodies[0];
      clear(body);
      (data.entries || []).forEach(function (e) {
        var tr = document.createElement("tr");
        if (e.kind === "admission-refused") { tr.className = "refused"; }
        if (e.kind === "admitted") { tr.className = "admitted"; }
        tr.appendChild(text("td", e.seq));
        tr.appendChild(text("td", e.recordedAt));
        tr.appendChild(text("td", e.kind, "k"));
        var what = document.createElement("td");
        what.textContent = describe(e);
        if (e.supersedes) { what.appendChild(text("span", "supersedes entry " + e.supersedes, "sub2")); }
        tr.appendChild(what);
        tr.appendChild(text("td", (e.hash || "").slice(0, 10), "hashy"));
        body.appendChild(tr);
      });
      paintChain(data.chain);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  function describe(e) {
    var parts = [];
    if (e.ticketId) { parts.push(e.ticketId); }
    if (e.slotId) { parts.push(e.slotId); }
    if (e.places) { parts.push(e.places + "p"); }
    if (e.capacity) { parts.push("cap " + e.capacity); }
    if (e.amountMinor) { parts.push(money(e.amountMinor)); }
    if (e.method) { parts.push(e.method); }
    if (e.reference) { parts.push("ref " + e.reference); }
    if (e.confirmedBy) { parts.push("by " + e.confirmedBy); }
    if (e.occurredOn) { parts.push("happened " + e.occurredOn); }
    if (e.outcome) { parts.push(e.outcome); }
    if (e.note) { parts.push(e.note); }
    return parts.join("  ·  ");
  }

  function verify() {
    api("GET", "/api/verify").then(function (result) {
      var host = $("verify-result");
      clear(host);
      var panel = document.createElement("div");
      panel.className = "verdict " + (result.ok ? "ok" : "no");
      panel.appendChild(text("p", result.ok
        ? "The ledger checks out."
        : "THE LEDGER DOES NOT CHECK OUT — entry " + result.breakSeq + ".", "head"));
      panel.appendChild(text("p", result.detail, "why"));
      panel.appendChild(text("p", result.ok
        ? "This means no entry has been altered, reordered, removed from the middle or inserted into the middle since this tool wrote it. It does NOT mean a confirmed payment really arrived — only you can say that — and it does not stop somebody rewriting the whole file."
        : "Compare the file against your backup before you trust any figure in this tool.", "do"));
      host.appendChild(panel);
      paintChain(result);
    }).catch(function (err) { flash(err.message, "bad"); });
  }

  // ---------- wiring ----------

  $("sell-date").addEventListener("change", loadSellSlots);
  $("sell-slot").addEventListener("change", paintTotal);
  $("sell-issue").addEventListener("click", issue);
  $("sell-clear").addEventListener("click", function () {
    $("sell-holder").value = "";
    Array.prototype.slice.call(document.querySelectorAll("[data-tariff]")).forEach(function (i) { i.value = "0"; });
    clear($("sell-result"));
    paintTotal();
    flash("");
  });
  $("scan-go").addEventListener("click", scan);
  $("scan-input").addEventListener("keydown", function (event) {
    // A hardware QR scanner types the code and presses Enter.
    if (event.key === "Enter" && !event.shiftKey) { event.preventDefault(); scan(); }
  });
  $("slots-date").addEventListener("change", loadSlots);
  $("day-go").addEventListener("click", openDay);
  $("slot-go").addEventListener("click", openSlot);
  $("tickets-date").addEventListener("change", loadTickets);
  $("tickets-slot").addEventListener("change", loadTickets);
  $("set-save").addEventListener("click", saveSettings);
  $("set-market").addEventListener("change", function () {
    $("field-upi").hidden = this.value !== "IN";
    $("field-qrph").hidden = this.value !== "PH";
    $("field-wallet").hidden = this.value !== "PH";
  });
  $("tariff-save").addEventListener("click", saveTariff);
  $("verify-go").addEventListener("click", verify);

  loadState().then(function (data) {
    ["sell-date", "slots-date", "day-date", "slot-date", "tickets-date", "scan-on"].forEach(function (id) {
      if (!$(id).value) { $(id).value = data.today; }
    });
    $("scan-at").value = data.now;
    return loadSellSlots();
  }).catch(function (err) {
    flash("Could not read the register: " + err.message, "bad");
  });
})();
