// Package serve implements `svod serve`: a local web UI with a live
// plan tree, page details (markdown / storage / preview), warnings and
// a push button streaming its log over SSE. Static assets are embedded;
// the server binds to localhost by default and needs no build chain.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ehles/svod/internal/app"
	"github.com/ehles/svod/internal/client"
	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/pusher"
)

//go:embed static
var staticFS embed.FS

// staticSub is the static/ subtree, served at /static/.
var staticSub = func() fs.FS {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()

// Deps wires the server; NewClient is injectable for tests.
type Deps struct {
	AppOpts app.Options
	Token   string
	Version string
}

// Server is the serve HTTP handler set.
type Server struct {
	deps Deps

	mu      sync.Mutex // guards push fields
	pushing bool

	broker *broker
}

// New builds a Server.
func New(deps Deps) *Server {
	return &Server{deps: deps, broker: newBroker()}
}

// routes builds the shared mux.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticSub)))
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /api/plan", s.handlePlan)
	mux.HandleFunc("GET /api/page", s.handlePage)
	mux.HandleFunc("GET /api/attachment", s.handleAttachment)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("POST /api/push", s.handlePush)
	return mux
}

// ListenAndServe starts the HTTP server on addr.
func (s *Server) ListenAndServe(addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.ListenAndServe()
}

// Handler exposes the routes for httptest.
func (s *Server) Handler() http.Handler { return s.routes() }

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(data) //nolint:errcheck
}

// ---------------------------------------------------------------------------
// API types

type treeNode struct {
	Rel        string      `json:"rel"`
	Title      string      `json:"title"`
	Kind       string      `json:"kind"` // create/update/move/ok/none
	Reason     string      `json:"reason,omitempty"`
	SourceFile string      `json:"sourceFile,omitempty"`
	PageID     string      `json:"pageId,omitempty"`
	Attach     []string    `json:"attach,omitempty"`
	Children   []*treeNode `json:"children,omitempty"`
}

type pruneInfo struct {
	Rel    string `json:"rel"`
	PageID string `json:"pageId"`
	Title  string `json:"title,omitempty"`
}

type counts struct {
	Create int `json:"create"`
	Update int `json:"update"`
	Move   int `json:"move"`
	Noop   int `json:"noop"`
	Prune  int `json:"prune"`
}

type planResponse struct {
	Target    string      `json:"target"`
	Counts    counts      `json:"counts"`
	Tree      *treeNode   `json:"tree"`
	Prunes    []pruneInfo `json:"prunes"`
	Warnings  []string    `json:"warnings"`
	PushReady bool        `json:"pushReady"`
	Pushing   bool        `json:"pushing"`
	Version   string      `json:"version"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	p, err := app.Prepare(s.deps.AppOpts)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	resp := planResponse{
		Target:    planTarget(p),
		Prunes:    []pruneInfo{},
		Warnings:  p.Warnings,
		PushReady: s.deps.Token != "",
		Version:   s.deps.Version,
	}
	s.mu.Lock()
	resp.Pushing = s.pushing
	s.mu.Unlock()

	byPath := map[string]*planner.Action{}
	for _, a := range p.Actions {
		byPath[a.Page.RelPath] = a
		switch a.Kind {
		case planner.Create:
			resp.Counts.Create++
		case planner.Update:
			resp.Counts.Update++
		case planner.Move:
			resp.Counts.Move++
		case planner.Noop:
			resp.Counts.Noop++
		}
	}
	for _, pr := range p.Prunes {
		resp.Prunes = append(resp.Prunes, pruneInfo{Rel: pr.Rel, PageID: pr.PageState.PageID, Title: pr.PageState.Title})
		resp.Counts.Prune++
	}
	resp.Tree = buildTree(p.Root, byPath)
	writeJSON(w, http.StatusOK, resp)
}

func planTarget(p *app.Pipeline) string {
	t := p.Cfg.URL + " · " + p.Cfg.Space
	if p.Cfg.RootPage != 0 {
		t += fmt.Sprintf(" · under page %d", p.Cfg.RootPage)
	}
	return t
}

func buildTree(page *mapping.Page, byPath map[string]*planner.Action) *treeNode {
	n := &treeNode{
		Rel:        page.RelPath,
		Title:      page.Title,
		SourceFile: page.SourceFile,
	}
	if a := byPath[page.RelPath]; a != nil {
		n.Kind = string(a.Kind)
		n.Reason = a.Reason
		n.PageID = a.PageID
		for _, op := range a.Attach {
			n.Attach = append(n.Attach, op.Name)
		}
	} else {
		n.Kind = "none"
	}
	for _, c := range page.Children {
		n.Children = append(n.Children, buildTree(c, byPath))
	}
	return n
}

func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("rel")
	p, err := app.Prepare(s.deps.AppOpts)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for _, page := range p.Root.Flat() {
		if page.RelPath != rel {
			continue
		}
		res := p.Rendered[page.RelPath]
		pageID := ""
		if ps := p.State.Pages[page.RelPath]; ps != nil {
			pageID = ps.PageID
		}
		resp := map[string]any{
			"rel":        page.RelPath,
			"title":      page.Title,
			"source":     page.SourceFile,
			"storage":    res.Storage,
			"markdown":   "",
			"confluence": confluenceURL(p.Cfg.URL, p.Cfg.Space, pageID),
			"pageId":     pageID,
		}
		if page.Doc != nil {
			resp["markdown"] = string(page.Doc.Body)
		}
		atts := []map[string]string{}
		for _, a := range res.Attachments {
			atts = append(atts, map[string]string{"name": a.Name, "sha": a.SHA256[:8]})
		}
		resp["attachments"] = atts
		writeJSON(w, http.StatusOK, resp)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such page: " + rel})
}

// confluenceURL builds a link to the page in the web UI ("" if unknown).
func confluenceURL(baseURL, space, pageID string) string {
	if pageID == "" {
		return ""
	}
	return strings.TrimRight(baseURL, "/") + "/spaces/" + space + "/pages/" + pageID
}

func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("rel")
	name := r.URL.Query().Get("name")
	p, err := app.Prepare(s.deps.AppOpts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res, ok := p.Rendered[rel]
	if !ok {
		http.Error(w, "unknown page", http.StatusNotFound)
		return
	}
	for _, a := range res.Attachments {
		if a.Name == name {
			w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(a.Source)))
			http.ServeFile(w, r, a.Source)
			return
		}
	}
	http.Error(w, "no such attachment", http.StatusNotFound)
}

// ---------------------------------------------------------------------------
// push

type pushRequest struct {
	Prune       bool `json:"prune"`
	PruneDelete bool `json:"pruneDelete"`
	Adopt       bool `json:"adopt"`
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	if s.deps.Token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "SVOD_TOKEN is not set; restart serve with a token"})
		return
	}
	var req pushRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Prune && req.PruneDelete {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "prune and pruneDelete are mutually exclusive"})
		return
	}

	s.mu.Lock()
	if s.pushing {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a push is already running"})
		return
	}
	s.pushing = true
	s.mu.Unlock()

	go s.runPush(req)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "push started"})
}

func (s *Server) runPush(req pushRequest) {
	defer func() {
		s.mu.Lock()
		s.pushing = false
		s.mu.Unlock()
	}()

	mode := pusher.PruneNone
	if req.PruneDelete {
		mode = pusher.PruneDelete
	} else if req.Prune {
		mode = pusher.PruneArchive
	}
	p, err := app.Prepare(s.deps.AppOpts)
	if err != nil {
		s.broker.broadcast("error", err.Error())
		return
	}
	cl, err := client.New(client.Options{
		BaseURL:  p.Cfg.URL,
		Token:    s.deps.Token,
		CAFile:   p.Cfg.CAFile,
		Insecure: s.deps.AppOpts.Insecure,
	})
	if err != nil {
		s.broker.broadcast("error", err.Error())
		return
	}
	logf := func(format string, args ...any) {
		s.broker.broadcast("log", fmt.Sprintf(format, args...))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	opts := pusher.Options{PruneMode: mode, Adopt: req.Adopt}
	stats, err := pusher.Push(ctx, cl, p.Cfg.Space, pusher.FormatRootPage(p.Cfg.RootPage), p.Actions, p.Prunes, p.State, p.Cfg.StatePath(), app.VersionMessage(p.Cfg.Dir), opts, logf)
	if err != nil {
		s.broker.broadcast("error", err.Error())
		return
	}
	s.broker.broadcast("done", fmt.Sprintf("created %d · updated %d · moved %d · adopted %d · unchanged %d · attachments %d · pruned %d",
		stats.Created, stats.Updated, stats.Moved, stats.Adopted, stats.Noop, stats.Attachments, stats.Pruned))
}

// ---------------------------------------------------------------------------
// SSE broker

type event struct {
	Type string // log | done | error
	Data string
}

type broker struct {
	mu   sync.Mutex
	subs map[chan event]bool
}

func newBroker() *broker { return &broker{subs: map[chan event]bool{}} }

func (b *broker) subscribe() chan event {
	ch := make(chan event, 64)
	b.mu.Lock()
	b.subs[ch] = true
	b.mu.Unlock()
	return ch
}

func (b *broker) unsubscribe(ch chan event) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
}

func (b *broker) broadcast(typ, data string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- event{typ, data}:
		default: // slow consumer: drop rather than block the push
		}
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := s.broker.subscribe()
	defer s.broker.unsubscribe(ch)
	fmt.Fprint(w, "event: hello\ndata: {}\n\n")
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			data, _ := json.Marshal(ev.Data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			fl.Flush()
		}
	}
}
