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
	"encoding/json"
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
	"diana/internal/memory"
	"diana/internal/model"
	"diana/internal/store"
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
	// exposes an unauthenticated surface to the LAN where a peer can
	// BOTH chat with diana AND approve/deny shell confirmations
	// (authorizing arbitrary guarded-command execution).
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
// net.JoinHostPort. Used by the cmd/diana startup line.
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
	// confirmer bridges shell confirmations to the SSE UI; set via
	// BindConfirmer before the server listens (runServe's
	// guarantee). Nil until bound: an unbound server can never have
	// a pending confirmation, so POST /confirm answers 409 — which
	// is truthful.
	confirmer *Confirmer
	// memory is the tier-1 store behind the read-only memory
	// browser (GET /memory); set via BindMemory before the server
	// listens (runServe's guarantee). Nil until bound: GET /memory
	// answers 503 — which is truthful.
	memory *memory.Store
	// tier2 is the tier-2 record store behind the read-only memory
	// browser's records section (GET /memory, 020); set via BindTier2
	// before the server listens (runServe's guarantee). Nil until
	// bound: the browser serves BOTH tiers, so a half-bound server
	// answers 503 — which is truthful.
	tier2 *store.Store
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

// BindConfirmer wires c to this server: it records the confirmer and
// binds it to the server's hub (the web analogue of tui.Run's
// conf.bind). runServe calls it once, BEFORE Listen — no traffic
// exists yet.
func (s *Server) BindConfirmer(c *Confirmer) {
	s.confirmer = c
	c.bind(s.hub)
}

// BindMemory wires the tier-1 store m to this server for the
// read-only memory browser (GET /memory, 018). runServe calls it
// once, BEFORE Listen — the BindConfirmer precedent: New's signature
// must not change (newTestServer calls New directly), and an unbound
// server answers 503, which is truthful.
func (s *Server) BindMemory(m *memory.Store) {
	s.memory = m
}

// BindTier2 wires the tier-2 record store t to this server for the
// read-only memory browser's records section (GET /memory, 020).
// runServe calls it once, BEFORE Listen — the BindMemory precedent.
func (s *Server) BindTier2(t *store.Store) {
	s.tier2 = t
}

// Serve serves ln until ctx is done, then shuts down gracefully:
// hub.close() FIRST (which unblocks the open SSE handlers), then
// http.Server.Shutdown with a 5s timeout. Serve returns nil on a
// clean shutdown. The caller owns Listen (cmd/diana/serve.go): the
// startup line must print only after a successful Listen (the 016 F2
// fix), which is why the listen seam lives outside this method.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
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
// assets, GET /events is the SSE stream, POST /chat starts a turn,
// POST /confirm answers a pending shell confirmation, GET /memory
// serves the tier-1 memory files (018) and the tier-2 records
// section (020).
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
	mux.HandleFunc("POST /confirm", s.handleConfirm)
	mux.HandleFunc("GET /memory", s.handleMemory)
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

// handleConfirm answers the pending shell confirmation. The form
// field "decision" must be exactly "approve" or "deny" (the pair
// mirrors the card's button labels and the shell semantics: approve →
// run, deny → the ErrUserDenied path); anything else — including
// missing and non-form bodies, which decay to "" exactly like /chat —
// is 400. No pending confirmation (resolve returned false — including
// the nil-confirmer case: an unbound server can never have one) is
// 409. Success is 200 with an EMPTY body: the decision's effect flows
// via /events and the continuing turn, never the POST response (the
// /chat 202-empty discipline). The handler never touches the hub
// directly; it delegates to the confirmer's resolve.
func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	decision := r.FormValue("decision")
	if decision != "approve" && decision != "deny" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "decision must be approve or deny")
		return
	}
	if s.confirmer == nil || !s.confirmer.resolve(decision == "approve") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, "no confirmation is pending")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// memoryRecordsLimit caps how many tier-2 records GET /memory returns
// (the handler's List limit): single-user localhost, small store —
// the cap bounds the payload (the defaultSearchLimit precedent in
// internal/tools).
const memoryRecordsLimit = 50

// memoryExcerptMaxRunes caps the one-line body excerpt of each
// record (020).
const memoryExcerptMaxRunes = 120

// memoryExcerpt flattens body onto one line and caps it at
// memoryExcerptMaxRunes runes, marking truncation with an ellipsis.
// It mirrors internal/tools/memory.go's excerpt() rule EXACTLY; the
// rule is duplicated rather than shared because a shared package
// would be a drive-by refactor (recorded limitation 4).
func memoryExcerpt(body string) string {
	flat := strings.Join(strings.Fields(body), " ")
	runes := []rune(flat)
	if len(runes) > memoryExcerptMaxRunes {
		return string(runes[:memoryExcerptMaxRunes]) + "…"
	}
	return flat
}

// memoryRecord is one tier-2 record in the GET /memory payload. The
// field order mirrors store.Record's (ID, Kind, Title) with Excerpt
// in Body's place: the wire carries the one-line excerpt, not the
// full body. NO omitempty anywhere: an empty excerpt marshals as ""
// (the 018 rule).
type memoryRecord struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
}

// memorySnapshot is the JSON body of GET /memory: the RAW contents
// of the two tier-1 files (NOT memory.Store.Render's system-prompt
// format), field names mirroring memory.Snapshot's fields and
// marshalled in that declaration order (profile, then notes), then
// the tier-2 records section (020: appended at the END, preserving
// the existing byte prefix — the 018 confirmPayload precedent).
type memorySnapshot struct {
	Profile string         `json:"profile"`
	Notes   string         `json:"notes"`
	Records []memoryRecord `json:"records"`
}

// handleMemory serves the read-only memory browser (018, 020): the
// raw contents of profile.md and memory.md as JSON, plus the tier-2
// records section — up to memoryRecordsLimit records, newest first,
// each carrying a one-line memoryExcerpt of its body. The handler
// takes ZERO user input — no query, no path, no body parameters —
// and the memory package's FileID enum means there is no
// path-traversal surface at all; it calls Load and List ONLY, never
// a write or search method (the read-only browser — Search would
// need a user query). A server with EITHER tier unbound (test-only —
// runServe binds both before Listen) answers 503: the browser serves
// both tiers, so a half-bound server is a wiring bug and 503 is
// truthful. Load/List error (real I/O failure only — missing files
// are empty, not errors): 500 with ONE fixed string for any memory
// failure — the path is near-unreachable (config.Load creates the
// data dir itself) and no logging surface exists to make detail
// actionable (recorded limitation 9).
func (s *Server) handleMemory(w http.ResponseWriter, _ *http.Request) {
	if s.memory == nil || s.tier2 == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, "memory browser is unavailable")
		return
	}
	snap, err := s.memory.Load()
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "memory browser failed to load")
		return
	}
	// Tier-1 FIRST, tier-2 second: the one fixed 500 string covers
	// ANY memory failure.
	records, err := s.tier2.List(memoryRecordsLimit)
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "memory browser failed to load")
		return
	}
	// make guarantees non-nil, so zero records marshals as
	// "records":[] regardless of List's return.
	recs := make([]memoryRecord, 0, len(records))
	for _, r := range records {
		recs = append(recs, memoryRecord{
			ID:      r.ID,
			Kind:    r.Kind,
			Title:   r.Title,
			Excerpt: memoryExcerpt(r.Body),
		})
	}
	b, err := json.Marshal(memorySnapshot{Profile: snap.Profile, Notes: snap.Notes, Records: recs})
	if err != nil {
		// Unreachable: the payload carries strings and integers
		// only (the encodeFrame precedent degrades rather than
		// panics).
		b = []byte("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(b)
}

// runTurn runs one agent turn on the goroutine handleChat started;
// turnMu is held until it returns. The turn runs on
// context.Background(): an SSE disconnect NEVER cancels a running
// turn (EventSource reconnects; a transient network blip must not kill
// work already in flight — the agent loop's ctx exists for model/tool
// cancellation, not for client presence).
func (s *Server) runTurn(msg string) {
	defer s.turnMu.Unlock()

	// 018: the streamed content is accumulated here (NOT from Run's
	// return value, which is last-iteration-only for multi-iteration
	// turns — agent.go's content resets per iteration) so the render
	// frame parses exactly what the bubble shows. The write happens
	// BEFORE the empty-check: an empty write is a no-op, so this is
	// equivalent to post-skip accumulation.
	var sb strings.Builder

	onDelta := func(d model.Delta) error {
		sb.WriteString(d.Content)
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
	// 018: the reply's accumulated text is parsed and rendered into
	// the bubble BEFORE done (done stays the terminal frame). The
	// skip rule keeps plain-text turns byte-identical: every 016/017
	// stub reply is one plain paragraph, so no render frame ever
	// fires for them.
	if blocks := parseMarkdown(sb.String()); needsRender(blocks) {
		s.hub.broadcast(renderFrame(blocks))
	}
	s.hub.broadcast(doneFrame())
}
