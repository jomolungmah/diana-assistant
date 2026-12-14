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

  // 018: the render event replaces the current reply bubble with the
  // server-parsed markdown document. It arrives BEFORE done in the
  // same turn (render strictly precedes done), so in the normal flow
  // currentBubble is the bubble the deltas built. The null guard
  // covers the SSE reconnect/drop edge: a client that reconnects
  // mid-turn may see a render frame before any delta — in that case
  // there is no bubble to rebuild and nothing is done. Defensive
  // style like the delta/tool listeners: a parse failure or an
  // unknown block/span type (or any field off the pinned shape)
  // means do NOTHING — the raw bubble stays, never throw. The
  // listener never touches #status (#status tracks connection state
  // only — 016 discipline). Every node is createElement'd and every
  // string set via textContent (zero HTML-markup insertion — grep-pinned).
  es.addEventListener("render", function (event) {
    var parsed;
    try {
      parsed = JSON.parse(event.data);
    } catch (e) {
      return; // raw bubble stays
    }
    if (!validRenderPayload(parsed)) {
      return; // raw bubble stays
    }
    if (!currentBubble) {
      return; // reconnect edge: no bubble was ever started
    }
    currentBubble.textContent = "";
    for (var i = 0; i < parsed.blocks.length; i++) {
      var block = parsed.blocks[i];
      var el;
      switch (block.type) {
        case "paragraph":
          el = buildSpans("p", block.spans);
          break;
        case "heading":
          el = buildSpans("h" + block.level, block.spans);
          break;
        case "code":
          el = document.createElement("pre");
          var codeEl = document.createElement("code");
          codeEl.textContent = block.text;
          el.appendChild(codeEl);
          break;
        case "list":
          el = document.createElement(block.ordered ? "ol" : "ul");
          for (var j = 0; j < block.items.length; j++) {
            el.appendChild(buildSpans("li", block.items[j]));
          }
          break;
      }
      currentBubble.appendChild(el);
    }
  });

  // validRenderPayload checks the payload against the pinned render
  // shape before anything is rebuilt: blocks an array of the four
  // known block types with well-formed fields, list items arrays of
  // well-formed spans, every span one of the five known types with a
  // string text (links additionally a string href). Anything else is
  // rejected whole — the raw bubble stays.
  function validRenderPayload(parsed) {
    if (!parsed || !Array.isArray(parsed.blocks)) {
      return false;
    }
    for (var i = 0; i < parsed.blocks.length; i++) {
      var block = parsed.blocks[i];
      if (!block || typeof block !== "object") {
        return false;
      }
      switch (block.type) {
        case "paragraph":
          if (!validSpans(block.spans)) {
            return false;
          }
          break;
        case "heading":
          if (typeof block.level !== "number" || block.level < 1 || block.level > 6) {
            return false;
          }
          if (!validSpans(block.spans)) {
            return false;
          }
          break;
        case "code":
          if (typeof block.text !== "string") {
            return false;
          }
          break;
        case "list":
          if (typeof block.ordered !== "boolean") {
            return false;
          }
          if (!Array.isArray(block.items)) {
            return false;
          }
          for (var j = 0; j < block.items.length; j++) {
            if (!validSpans(block.items[j])) {
              return false;
            }
          }
          break;
        default:
          return false; // unknown block type
      }
    }
    return true;
  }

  // validSpans checks one span array (a paragraph/heading's spans or
  // a list item's spans) against the pinned span shapes.
  function validSpans(spans) {
    if (!Array.isArray(spans)) {
      return false;
    }
    for (var i = 0; i < spans.length; i++) {
      var span = spans[i];
      if (!span || typeof span !== "object") {
        return false;
      }
      if (typeof span.text !== "string") {
        return false;
      }
      switch (span.type) {
        case "text":
        case "code":
        case "bold":
        case "italic":
          break;
        case "link":
          if (typeof span.href !== "string") {
            return false;
          }
          break;
        default:
          return false; // unknown span type
      }
    }
    return true;
  }

  // buildSpans creates one element (tag) filled with a span array:
  // every span becomes a createElement'd node (or a text node) with
  // its text set via textContent ONLY — never via HTML markup. The href is
  // set ONLY from a link span's server-validated href (http/https
  // only, markdown.go); rel is always noopener noreferrer; no target
  // (same-tab navigation — limitation 11).
  function buildSpans(tag, spans) {
    var el = document.createElement(tag);
    for (var i = 0; i < spans.length; i++) {
      var span = spans[i];
      var text = span.text;
      var node;
      switch (span.type) {
        case "text":
          node = document.createTextNode(text);
          break;
        case "code":
          node = document.createElement("code");
          node.textContent = text;
          break;
        case "bold":
          node = document.createElement("strong");
          node.textContent = text;
          break;
        case "italic":
          node = document.createElement("em");
          node.textContent = text;
          break;
        case "link":
          node = document.createElement("a");
          node.textContent = text;
          node.href = span.href;
          node.rel = "noopener noreferrer";
          break;
      }
      el.appendChild(node);
    }
    return el;
  }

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

  // 018: the memory browser — a read-only panel toggled from the
  // header. The toggle button and the panel are created client-side
  // (index.html stays untouched — the 017 rule carries): the button
  // goes into the header after #status (the header has no id;
  // querySelector by tag matches exactly one), the panel into <main>
  // between #transcript and #chat-form. EVERY open re-fetches
  // GET /memory — fresh data, no cache (limitation 8). The response
  // is JSON with two raw file contents; the panel is rebuilt with
  // createElement + textContent ONLY (zero HTML-markup insertion — grep-pinned).
  var headerEl = document.querySelector("header");
  var memoryToggle = document.createElement("button");
  memoryToggle.type = "button";
  memoryToggle.className = "memory-toggle";
  memoryToggle.textContent = "Memory";
  memoryToggle.setAttribute("aria-expanded", "false");

  var memoryPanel = document.createElement("section");
  memoryPanel.className = "memory-panel";
  memoryPanel.hidden = true;

  memoryToggle.addEventListener("click", function () {
    var open = memoryPanel.hidden;
    memoryPanel.hidden = !open;
    memoryToggle.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) {
      loadMemory();
    }
  });

  function loadMemory() {
    fetch("/memory").then(function (response) {
      if (!response.ok) {
        // The server's fixed-string body (503 "memory browser is
        // unavailable" / 500 "memory browser failed to load").
        return response.text().then(showMemoryError);
      }
      return response.json().then(function (parsed) {
        clearMemoryPanel(); // rebuild: every open starts from empty
        if (
          !parsed ||
          typeof parsed.profile !== "string" ||
          typeof parsed.notes !== "string" ||
          !Array.isArray(parsed.records)
        ) {
          showMemoryError("the memory request failed");
          return;
        }
        // Panel block order pinned (020): profile.md, memory.md,
        // then the records section.
        showMemoryFile("profile.md", parsed.profile);
        showMemoryFile("memory.md", parsed.notes);
        showMemoryRecords(parsed.records);
      });
    }).catch(function () {
      // Fixed-string precedent (the confirm card's catch above).
      showMemoryError("the memory request failed");
    });
  }

  function clearMemoryPanel() {
    while (memoryPanel.firstChild) {
      memoryPanel.removeChild(memoryPanel.firstChild);
    }
  }

  function showMemoryError(message) {
    clearMemoryPanel();
    var p = document.createElement("p");
    p.className = "memory-error";
    p.textContent = message;
    memoryPanel.appendChild(p);
  }

  function showMemoryFile(name, contents) {
    var div = document.createElement("div");
    div.className = "memory-file";
    var h3 = document.createElement("h3");
    h3.textContent = name;
    div.appendChild(h3);
    var pre = document.createElement("pre");
    // Empty state (020): the EXACT string "(empty)" inside the
    // existing pre element. Whitespace-only contents render
    // verbatim (limitation 8).
    pre.textContent = contents === "" ? "(empty)" : contents;
    div.appendChild(pre);
    memoryPanel.appendChild(div);
  }

  // 020: the tier-2 records section — a div.memory-records with an
  // "Records" heading, appended after the two file blocks. Server
  // order is newest-first; the client does NO re-sorting. Every
  // node is built with createElement and every string assigned via
  // textContent (the file-wide rule carries).
  function showMemoryRecords(records) {
    var div = document.createElement("div");
    div.className = "memory-records";
    var h3 = document.createElement("h3");
    h3.textContent = "Records";
    div.appendChild(h3);
    if (records.length === 0) {
      var empty = document.createElement("p");
      empty.className = "memory-empty";
      empty.textContent = "(no records yet)";
      div.appendChild(empty);
      memoryPanel.appendChild(div);
      return;
    }
    for (var i = 0; i < records.length; i++) {
      var r = records[i];
      // Defensive field guard (the 018 style): one malformed
      // record fails the whole section rather than rendering junk.
      if (
        !r ||
        typeof r.id !== "number" ||
        typeof r.kind !== "string" ||
        typeof r.title !== "string" ||
        typeof r.excerpt !== "string"
      ) {
        showMemoryError("the memory request failed");
        return;
      }
      // Field order mirrors the tool-result line (id/kind/title/
      // body): meta, title, then the excerpt — the excerpt element
      // is OMITTED when the excerpt is empty (an empty body is
      // legal; the JSON always carries the field, the DOM does not
      // carry the element).
      var card = document.createElement("div");
      card.className = "memory-record";
      var meta = document.createElement("p");
      meta.className = "memory-record-meta";
      meta.textContent = "#" + r.id + " " + r.kind;
      card.appendChild(meta);
      var h4 = document.createElement("h4");
      h4.textContent = r.title;
      card.appendChild(h4);
      if (r.excerpt !== "") {
        var excerpt = document.createElement("p");
        excerpt.className = "memory-record-excerpt";
        excerpt.textContent = r.excerpt;
        card.appendChild(excerpt);
      }
      div.appendChild(card);
    }
    memoryPanel.appendChild(div);
  }

  headerEl.appendChild(memoryToggle);
  form.parentElement.insertBefore(memoryPanel, form);
})();