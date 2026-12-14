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