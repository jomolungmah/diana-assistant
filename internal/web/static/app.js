// diana web UI client. SECURITY: every piece of user/model text is
// inserted via textContent ONLY — this file never assigns HTML markup
// (grep-pinned); encoding/json's <>& escaping in the SSE frames is
// defense in depth on top of that.
(function () {
  "use strict";

  var transcript = document.getElementById("transcript");
  var form = document.getElementById("chat-form");
  var input = document.getElementById("chat-input");
  var sendButton = document.getElementById("chat-send");
  var statusEl = document.getElementById("status");

  // currentBubble is the diana reply bubble deltas append to; null
  // when no reply is being streamed (done/error close it).
  var currentBubble = null;
  // inputEnabled guards the enable-on-first-connected step: the
  // server resends the connected frame on every reconnect, but the
  // input must only be enabled once.
  var inputEnabled = false;

  function addLine(className) {
    var div = document.createElement("div");
    div.className = className;
    transcript.appendChild(div);
    return div;
  }

  function addUserBubble(text) {
    addLine("bubble user").textContent = text;
  }

  function addErrorLine(message) {
    addLine("error-line").textContent = message;
    // The partial reply bubble stays in the transcript; the next
    // turn starts a fresh one.
    currentBubble = null;
  }

  // The 017 confirm card is created client-side (index.html stays
  // untouched): cards accumulate in the transcript as history, but
  // at most one is pending at a time (the server's single-slot
  // confirmer). The answer path is plain fetch(), NOT htmx: the card
  // is created dynamically, and fetch keeps the answer independent
  // of htmx's DOM processing (htmx remains for the static chat form
  // only). The confirm event does NOT touch #status (#status tracks
  // connection state only — 016 discipline); the card IS the signal.
  function addConfirmCard(command, rule, reason) {
    var card = document.createElement("div");
    card.className = "confirm-card";

    var label = document.createElement("div");
    label.textContent = "diana wants to run:";
    card.appendChild(label);

    var commandEl = document.createElement("pre");
    commandEl.className = "confirm-command";
    commandEl.textContent = command;
    card.appendChild(commandEl);

    var reasonEl = document.createElement("div");
    reasonEl.className = "confirm-reason";
    reasonEl.textContent = rule + ": " + reason;
    card.appendChild(reasonEl);

    var approveButton = document.createElement("button");
    approveButton.className = "confirm-approve";
    approveButton.textContent = "Approve";
    var denyButton = document.createElement("button");
    denyButton.className = "confirm-deny";
    denyButton.textContent = "Deny";
    card.appendChild(approveButton);
    card.appendChild(denyButton);

    function answer(decision) {
      fetch("/confirm", {
        method: "POST",
        body: new URLSearchParams({ decision: decision })
      }).then(function (response) {
        if (response.ok) {
          // Answered: disable both buttons and dim the card; it
          // stays in the transcript as history.
          approveButton.disabled = true;
          denyButton.disabled = true;
          card.classList.add("answered");
          return;
        }
        // 400/409 carry the server's text body (mirrors the /chat
        // handling below); this covers the double-click race — the
        // second click's 409 "no confirmation is pending" lands in
        // #status.
        return response.text().then(function (text) {
          statusEl.textContent = text;
        });
      }).catch(function () {
        statusEl.textContent = "the confirmation request failed";
      });
    }

    approveButton.addEventListener("click", function () {
      answer("approve");
    });
    denyButton.addEventListener("click", function () {
      answer("deny");
    });

    transcript.appendChild(card);
  }

  var es = new EventSource("/events");

  es.addEventListener("open", function () {
    statusEl.textContent = "connected";
  });

  // The server's connected frame is the handshake that authorizes
  // sending: input + send start disabled and are enabled here, which
  // kills the POST-before-SSE race deterministically.
  es.addEventListener("connected", function () {
    statusEl.textContent = "connected";
    if (!inputEnabled) {
      inputEnabled = true;
      input.disabled = false;
      sendButton.disabled = false;
      input.focus();
    }
  });

  // Two kinds of "error" reach this listener: the server's turn-error
  // frame (event: error, data {"message": ...}) and EventSource's own
  // connection-error event (no data). Data tells them apart.
  es.addEventListener("error", function (event) {
    if (!event.data) {
      // Connection-level error: EventSource retries on its own
      // (the server sends retry: 2000); nothing else to do.
      statusEl.textContent = "reconnecting…";
      return;
    }
    var message = "the turn failed";
    try {
      var parsed = JSON.parse(event.data);
      if (parsed && typeof parsed.message === "string" && parsed.message) {
        message = parsed.message;
      }
    } catch (e) {
      // keep the fallback message
    }
    addErrorLine(message);
  });

  es.addEventListener("delta", function (event) {
    var text = event.data;
    try {
      var parsed = JSON.parse(event.data);
      if (parsed && typeof parsed.text === "string") {
        text = parsed.text;
      }
    } catch (e) {
      // keep the raw data as the fallback
    }
    if (!currentBubble) {
      currentBubble = addLine("bubble diana");
    }
    currentBubble.textContent += text;
  });

  es.addEventListener("done", function () {
    currentBubble = null;
  });

  // 017: the confirm event renders the shell confirmation card. The
  // chat input stays ENABLED while a confirm is pending — the 409
  // "a turn is already running" is the established single-flight
  // signal (016 pin); client-side gating is deliberately not added.
  es.addEventListener("confirm", function (event) {
    var command = "";
    var rule = "";
    var reason = "";
    try {
      var parsed = JSON.parse(event.data);
      if (parsed) {
        if (typeof parsed.command === "string") {
          command = parsed.command;
        }
        if (typeof parsed.rule === "string") {
          rule = parsed.rule;
        }
        if (typeof parsed.reason === "string") {
          reason = parsed.reason;
        }
      }
    } catch (e) {
      // keep the fallbacks: the card renders what it can
    }
    addConfirmCard(command, rule, reason);
  });

  // 017: the tool event appends one tool-activity line. The server
  // renders the display line; the client stays trivial. JSON-parse
  // with raw-data fallback, mirroring the delta listener's structure
  // — the listeners stay independent (no shared-helper refactor).
  es.addEventListener("tool", function (event) {
    var text = event.data;
    try {
      var parsed = JSON.parse(event.data);
      if (parsed && typeof parsed.text === "string") {
        text = parsed.text;
      }
    } catch (e) {
      // keep the raw data as the fallback
    }
    addLine("tool-line").textContent = text;
  });

  // Form submission goes through htmx (hx-post + hx-swap="none" in
  // the page): the turn's output flows over /events, never through
  // the POST response. On 202 the user message is echoed as a
  // bubble; on 400/409 the server's text body lands in #status.
  form.addEventListener("htmx:afterRequest", function (event) {
    var xhr = event.detail.xhr;
    if (xhr.status === 202) {
      addUserBubble(input.value);
      input.value = "";
      input.focus();
    } else if (xhr.status === 400 || xhr.status === 409) {
      statusEl.textContent = xhr.responseText;
    }
  });
})();