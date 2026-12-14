// Package web implements diana's web UI channel: a localhost HTTP
// server (stdlib net/http + html/template + embed.FS + SSE) serving a
// single-page chat UI that streams the agent's replies live. The
// channel is started with `diana serve` (cmd/diana); one Agent session
// is shared for the server lifetime, with turns serialized.
//
// Vendored static assets (htmx ships as a static file, NOT a Go
// module — go.mod stays byte-frozen):
//
//	htmx 1.9.12 — https://unpkg.com/htmx.org@1.9.12/dist/htmx.min.js
//	license: 0BSD (Zero-Clause BSD) — https://unpkg.com/htmx.org@1.9.12/LICENSE
//	the full license text is vendored at static/LICENSE-htmx.txt
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"diana/internal/agent"
	"diana/internal/model"
)

// Defaults used when the [web] config section does not specify a
// value (raw pass-through: config.Load hands the zeros over, and Addr
// resolves them here, next to their consumer — the max_iters
// precedent in internal/config).
const (
	// DefaultPort is the listen port when [web] port is absent or 0.
	// 8787 because the user's model endpoint occupies :8080 — a
	// collision is a hard constraint.
	DefaultPort = 8787
	// DefaultBind is the listen address when [web] bind is absent:
	// loopback only. Note: changing the bind away from 127.0.0.1
	// exposes an unauthenticated chat + tool surface to the LAN.
	DefaultBind = "127.0.0.1"
)

//go:embed index.html static
var embedFS embed.FS

// indexTmpl renders the single-page UI. 016 passes no data: the page
// carries no user content (all dynamic text is client-side, via
// textContent only).
var indexTmpl = template.Must(template.ParseFS(embedFS, "index.html"))

// Addr resolves the listen address for port/bind: port <= 0 uses
// DefaultPort and an empty bind uses DefaultBind, joined with
// net.JoinHostPort. Used by Run and by the cmd/diana startup line.
func Addr(port int, bind string) string {
	if port <= 0 {
		port = DefaultPort
	}
	if bind == "" {
		bind = DefaultBind
	}
	return net.JoinHostPort(bind, strconv.Itoa(port))
}

// Server is diana's web UI server. One Agent is held for the server
// lifetime, so the conversation persists across turns exactly as in
// the REPL and TUI channels. Agent.Run is NOT safe for concurrent
// calls (the history slice is appended without a lock), so turns are
// serialized with turnMu.
type Server struct {
	// Agent is the session's agent; required.
	Agent *agent.Agent
	// Port is the listen port; <= 0 selects DefaultPort.
	Port int
	// Bind is the listen address; "" selects DefaultBind.
	Bind string

	// turnMu serializes turns: the POST handler TryLocks it and the
	// turn goroutine unlocks it via defer. A failed TryLock means a
	// turn is already running → 409, never queued.
	turnMu sync.Mutex
	// hub fans turn frames out to the SSE subscribers.
	hub *hub
}

// New builds a Server around ag listening on Addr(port, bind). The
// constructor exists because the unexported hub needs initialization.
func New(ag *agent.Agent, port int, bind string) *Server {
	return &Server{
		Agent: ag,
		Port:  port,
		Bind:  bind,
		hub:   newHub(),
	}
}

// Run listens on Addr and serves until ctx is done, then shuts down
// gracefully: hub.close() FIRST (which unblocks the open SSE handlers),
// then http.Server.Shutdown with a 5s timeout. Run returns nil on a
// clean shutdown; a Listen failure is wrapped "web: listen %s: %w".
func (s *Server) Run(ctx context.Context) error {
	addr := Addr(s.Port, s.Bind)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", addr, err)
	}
	return s.serve(ctx, ln)
}

// serve is the testable seam Run splits out: it serves ln until ctx is
// done, mapping http.ErrServerClosed to nil. The shutdown ordering is
// load-bearing: hub.close() must run BEFORE http.Server.Shutdown, or
// Shutdown blocks on the open SSE connections for its full timeout.
func (s *Server) serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{Handler: s.handler()}

	// No HTTP request timeouts in v1: localhost, single-user. Revisit
	// if the bind ever leaves loopback.
	srvErr := make(chan error, 1)
	go func() { srvErr <- hs.Serve(ln) }()

	select {
	case err := <-srvErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		// hub.close() FIRST: closing the subscriptions unblocks the
		// open SSE handlers, so Shutdown has nothing to wait for.
		s.hub.close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := hs.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("web: shutdown: %w", err)
		}
		return nil
	}
}

// handler builds the HTTP surface (the exact contract pinned by the
// spec): GET / serves the page, GET /static/* serves the vendored
// assets, GET /events is the SSE stream, POST /chat starts a turn.
func (s *Server) handler() http.Handler {
	staticFS, err := fs.Sub(embedFS, "static")
	if err != nil {
		// The embed directive guarantees static/ exists; a failure
		// here is a build-time mistake, not a runtime one.
		panic(fmt.Sprintf("web: static assets: %v", err))
	}

	mux := http.NewServeMux()
	// "GET /{$}" matches ONLY the exact root path: the bare "GET /"
	// pattern is the root subtree and would match every GET path,
	// shadowing the /chat 405.
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	mux.HandleFunc("GET /events", s.handleEvents)
	mux.HandleFunc("POST /chat", s.handleChat)
	return mux
}

// handleIndex serves the single-page UI. 016 passes no data to the
// template; the page carries no user content.
func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The template is static (no actions), so Execute cannot fail
	// halfway; an error here would be a template bug.
	_ = indexTmpl.Execute(w, nil)
}

// handleEvents is the SSE stream: on connect it writes the retry hint
// and ONE connected frame, then forwards every broadcast turn frame.
// The handler returns when the subscription channel closes (hub.close)
// or the client disconnects.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")

	sub := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)

	// The retry hint tells EventSource how long to wait before
	// reconnecting after a drop.
	fmt.Fprint(w, "retry: 2000\n\n")
	flusher.Flush()
	w.Write(connectedFrame())
	flusher.Flush()

	for {
		select {
		case frame, ok := <-sub.ch:
			if !ok {
				// The hub closed the subscription: return so
				// http.Server.Shutdown can complete.
				return
			}
			if _, err := w.Write(frame); err != nil {
				return // client gone
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// handleChat starts a turn. The form field "message" is trimmed; empty
// → 400 "message is empty". A turn already running → 409 "a turn is
// already running" — never queued (single-flight is the established
// product semantics; the TUI blocks new submissions while a turn
// runs). Otherwise 202 with an EMPTY body: the turn's output flows via
// /events only.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	msg := strings.TrimSpace(r.FormValue("message"))
	if msg == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "message is empty")
		return
	}
	if !s.turnMu.TryLock() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, "a turn is already running")
		return
	}
	w.WriteHeader(http.StatusAccepted)
	go s.runTurn(msg)
}

// runTurn runs one agent turn on the goroutine handleChat started;
// turnMu is held until it returns. The turn runs on
// context.Background(): an SSE disconnect NEVER cancels a running
// turn (EventSource reconnects; a transient network blip must not kill
// work already in flight — the agent loop's ctx exists for model/tool
// cancellation, not for client presence).
func (s *Server) runTurn(msg string) {
	defer s.turnMu.Unlock()

	onDelta := func(d model.Delta) error {
		if d.Content == "" {
			return nil // empty deltas are skipped (repl.go precedent)
		}
		s.hub.broadcast(deltaFrame(d.Content))
		// ALWAYS nil: a dead client drops frames (the hub drops them
		// for a full buffer); it never fails the turn.
		return nil
	}

	if _, err := s.Agent.Run(context.Background(), msg, onDelta); err != nil {
		s.hub.broadcast(errorFrame(err.Error()))
		return
	}
	s.hub.broadcast(doneFrame())
}
