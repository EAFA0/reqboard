// Package webui serves the embedded ReqBoard board and JSON API.
package webui

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed index.html assets/*
var webFS embed.FS

const reqboardDir = ".reqboard"

// Backend is the in-process bridge into the CLI core (snapshot + ui-action +
// read-only git diff).
type Backend interface {
	Snapshot(root string) (map[string]interface{}, error)
	Action(root string, msg map[string]interface{}) (map[string]interface{}, error)
	Diff(root, repo, file, symbol string, line, contextLines int) (map[string]interface{}, error)
}

// ActionError lets the backend surface structured CLI failures to HTTP clients.
type ActionError struct {
	Status  int
	Message string
	Detail  string
	Data    interface{}
}

func (e *ActionError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Board is one mounted workspace.
type Board struct {
	ID    string `json:"id"`
	Root  string `json:"root"`
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
}

// Options configures a Server.
type Options struct {
	Backend      Backend
	SingleRoot   string
	SingleID     string
	Boards       []Board
	BoardsConfig string
	SSHHost      string
}

// Server serves the embedded UI and API for one or many workspaces.
type Server struct {
	backend      Backend
	singleRoot   string
	singleID     string
	staticBoards []Board
	boardsConfig string
	sshHost      string

	cfgMu      sync.Mutex
	cfgLoaded  bool
	cfgModNano int64
	cfgSize    int64
	cfgBoards  []Board

	lockMu    sync.Mutex
	rootLocks map[string]*sync.Mutex
}

// NewServer builds a Server from Options.
func NewServer(opts Options) *Server {
	singleID := strings.TrimSpace(opts.SingleID)
	if singleID == "" {
		singleID = "default"
	}
	s := &Server{
		backend:      opts.Backend,
		singleRoot:   normalizeRoot(opts.SingleRoot),
		singleID:     singleID,
		boardsConfig: opts.BoardsConfig,
		sshHost:      strings.TrimSpace(opts.SSHHost),
		rootLocks:    map[string]*sync.Mutex{},
	}
	for _, b := range opts.Boards {
		nb := normalizeBoard(b)
		if nb.ID == "" || nb.Root == "" {
			continue
		}
		s.staticBoards = append(s.staticBoards, nb)
	}
	return s
}

func normalizeRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return filepath.Clean(root)
}

func normalizeBoard(b Board) Board {
	b.ID = strings.TrimSpace(b.ID)
	b.Root = normalizeRoot(b.Root)
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" && b.Root != "" {
		b.Name = filepath.Base(b.Root)
	}
	b.Ready = hasReqboard(b.Root)
	return b
}

func hasReqboard(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(root, reqboardDir))
	return err == nil && st.IsDir()
}

func (s *Server) lockRoot(root string) func() {
	s.lockMu.Lock()
	m := s.rootLocks[root]
	if m == nil {
		m = &sync.Mutex{}
		s.rootLocks[root] = m
	}
	s.lockMu.Unlock()
	m.Lock()
	return m.Unlock
}

type rawBoard struct {
	ID     string `json:"id"`
	GoalID string `json:"goal_id"`
	Root   string `json:"root"`
	Name   string `json:"name"`
	Title  string `json:"title"`
}

type rawBoardsConfig struct {
	Boards       []rawBoard `json:"boards"`
	Requirements []rawBoard `json:"requirements"`
}

func (s *Server) loadConfigBoards() []Board {
	if s.boardsConfig == "" {
		return nil
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	st, err := os.Stat(s.boardsConfig)
	if err != nil {
		if s.cfgLoaded {
			return append([]Board(nil), s.cfgBoards...)
		}
		return nil
	}
	modNano, size := st.ModTime().UnixNano(), st.Size()
	if s.cfgLoaded && modNano == s.cfgModNano && size == s.cfgSize {
		return append([]Board(nil), s.cfgBoards...)
	}
	data, rerr := os.ReadFile(s.boardsConfig)
	if rerr != nil {
		if s.cfgLoaded {
			return append([]Board(nil), s.cfgBoards...)
		}
		return nil
	}
	var cfg rawBoardsConfig
	if jerr := json.Unmarshal(data, &cfg); jerr != nil {
		if s.cfgLoaded {
			return append([]Board(nil), s.cfgBoards...)
		}
		return nil
	}
	items := append([]rawBoard{}, cfg.Boards...)
	items = append(items, cfg.Requirements...)
	var out []Board
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.GoalID)
		}
		root := normalizeRoot(item.Root)
		if id == "" && root != "" {
			id = filepath.Base(root)
		}
		if id == "" || root == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = strings.TrimSpace(item.Title)
		}
		out = append(out, normalizeBoard(Board{ID: id, Root: root, Name: name}))
	}
	s.cfgModNano, s.cfgSize = modNano, size
	s.cfgBoards = out
	s.cfgLoaded = true
	return append([]Board(nil), out...)
}

func (s *Server) allBoards() []Board {
	if s.singleRoot != "" {
		return []Board{normalizeBoard(Board{ID: s.singleID, Root: s.singleRoot})}
	}
	combined := make([]Board, 0, len(s.staticBoards)+4)
	index := map[string]int{}
	add := func(b Board) {
		if b.ID == "" || b.Root == "" {
			return
		}
		nb := normalizeBoard(b)
		if i, ok := index[nb.ID]; ok {
			combined[i] = nb
			return
		}
		index[nb.ID] = len(combined)
		combined = append(combined, nb)
	}
	for _, b := range s.staticBoards {
		add(b)
	}
	for _, b := range s.loadConfigBoards() {
		add(b)
	}
	return combined
}

func (s *Server) findBoard(id string) (Board, bool) {
	for _, b := range s.allBoards() {
		if b.ID == id {
			return normalizeBoard(b), true
		}
	}
	return Board{}, false
}

func allowedHostHeader(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	switch strings.ToLower(h) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowedHostHeader(r.Host) {
		writeJSON(w, http.StatusForbidden, map[string]interface{}{"ok": false, "error": "forbidden host header"})
		return
	}
	p := r.URL.Path
	if s.singleRoot != "" {
		if strings.HasPrefix(p, "/boards/") {
			s.serveBoardPrefixed(w, r, strings.TrimPrefix(p, "/boards/"))
			return
		}
		switch {
		case p == "/health":
			s.writeHealth(w, s.allBoards())
		case p == "/api/boards":
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "boards": s.allBoards()})
		case p == "/" || p == "/index.html":
			s.serveIndex(w, r)
		case p == "/api/snapshot":
			s.handleSnapshot(w, r, s.singleRoot)
		case p == "/api/version":
			s.handleVersion(w, r, s.singleRoot)
		case p == "/api/action":
			s.handleAction(w, r, s.singleRoot)
		case p == "/api/diff":
			s.handleDiff(w, r, s.singleRoot)
		case strings.HasPrefix(p, "/assets/"):
			s.serveAsset(w, r, strings.TrimPrefix(p, "/assets/"))
		case strings.HasPrefix(p, "/prd-assets/"):
			s.handlePRDAsset(w, r, s.singleRoot, strings.TrimPrefix(p, "/prd-assets/"))
		default:
			http.NotFound(w, r)
		}
		return
	}

	switch {
	case p == "/health":
		s.writeHealth(w, s.allBoards())
		return
	case p == "/api/boards":
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "boards": s.allBoards()})
		return
	case p == "/":
		boards := s.allBoards()
		if len(boards) > 0 {
			http.Redirect(w, r, "/boards/"+url.PathEscape(boards[0].ID)+"/", http.StatusFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "service": "reqboard-ui", "boards": []Board{}})
		return
	case strings.HasPrefix(p, "/boards/"):
		s.serveBoardPrefixed(w, r, strings.TrimPrefix(p, "/boards/"))
		return
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveBoardPrefixed(w http.ResponseWriter, r *http.Request, rest string) {
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	slash := strings.Index(rest, "/")
	if slash < 0 {
		board, ok := s.findBoard(rest)
		if !ok {
			http.NotFound(w, r)
			return
		}
		target := "/boards/" + url.PathEscape(board.ID) + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	id := rest[:slash]
	tail := rest[slash:]
	board, ok := s.findBoard(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "board not found: " + id})
		return
	}
	switch {
	case tail == "/" || tail == "/index.html":
		s.serveIndex(w, r)
	case strings.HasPrefix(tail, "/assets/"):
		s.serveAsset(w, r, strings.TrimPrefix(tail, "/assets/"))
	case strings.HasPrefix(tail, "/prd-assets/"):
		s.handlePRDAsset(w, r, board.Root, strings.TrimPrefix(tail, "/prd-assets/"))
	case tail == "/api/snapshot":
		s.handleSnapshot(w, r, board.Root)
	case tail == "/api/version":
		s.handleVersion(w, r, board.Root)
	case tail == "/api/action":
		s.handleAction(w, r, board.Root)
	case tail == "/api/diff":
		s.handleDiff(w, r, board.Root)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) writeHealth(w http.ResponseWriter, boards []Board) {
	if boards == nil {
		boards = []Board{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"service": "reqboard-ui",
		"boards":  boards,
	})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := webFS.ReadFile("index.html")
	if err != nil {
		http.Error(w, "index missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; script-src 'self'; connect-src 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("assets/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(filepath.Ext(name))
	switch strings.ToLower(filepath.Ext(name)) {
	case ".js":
		ct = "application/javascript; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".svg":
		ct = "image/svg+xml"
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]interface{}{"ok": false, "error": "method not allowed"})
		return
	}
	if !hasReqboard(root) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"ok": false, "error": "workspace not ready: " + root})
		return
	}
	unlock := s.lockRoot(root)
	snap, err := s.snapshotFor(root)
	unlock()
	if err != nil {
		s.writeBackendError(w, err)
		return
	}
	if r.Method == http.MethodHead {
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) snapshotFor(root string) (map[string]interface{}, error) {
	if s.backend == nil {
		return nil, fmt.Errorf("webui backend is not configured")
	}
	// Sample the version before reading the snapshot so a CLI write racing with
	// the read can only make the snapshot newer than its version, never older.
	ver := workspaceVersion(root)
	raw, err := s.backend.Snapshot(root)
	if err != nil {
		return nil, err
	}
	snap, err := normalizeSnapshot(raw)
	if err != nil {
		return nil, err
	}
	rewriteSnapshotImages(snap, root)
	if s.sshHost != "" {
		snap["ui_ssh_host"] = s.sshHost
	}
	snap["version"] = ver
	return snap, nil
}

func normalizeSnapshot(raw map[string]interface{}) (map[string]interface{}, error) {
	if raw == nil {
		return map[string]interface{}{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]interface{}{"ok": false, "error": "method not allowed"})
		return
	}
	if !hasReqboard(root) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"ok": false, "error": "workspace not ready: " + root})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"version": workspaceVersion(root),
	})
}

func workspaceVersion(root string) string {
	dir := filepath.Join(root, reqboardDir)
	h := sha256.New()
	names := []string{"events.jsonl", "dag.json", "bindings.json", "prd.md", "config.json"}
	for _, name := range names {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			fmt.Fprintf(h, "%s:missing;", name)
			continue
		}
		fmt.Fprintf(h, "%s:%d:%d;", name, st.ModTime().UnixNano(), st.Size())
	}
	srcDir := filepath.Join(dir, "sources")
	if entries, err := os.ReadDir(srcDir); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			st, err := os.Stat(filepath.Join(srcDir, name))
			if err != nil {
				continue
			}
			fmt.Fprintf(h, "src/%s:%d:%d;", name, st.ModTime().UnixNano(), st.Size())
		}
	}
	if st, err := os.Stat(dir); err == nil {
		fmt.Fprintf(h, "dir:%d;", st.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]interface{}{"ok": false, "error": "method not allowed"})
		return
	}
	if !hasReqboard(root) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"ok": false, "error": "workspace not ready: " + root})
		return
	}
	if s.backend == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "webui backend is not configured"})
		return
	}
	q := r.URL.Query()
	repo := strings.TrimSpace(q.Get("repo"))
	file := strings.TrimSpace(q.Get("file"))
	symbol := strings.TrimSpace(q.Get("symbol"))
	line, _ := strconv.Atoi(strings.TrimSpace(q.Get("line")))
	if line < 0 {
		line = 0
	}
	contextLines := 5
	if raw := strings.TrimSpace(q.Get("context")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			contextLines = n
		}
	}
	if contextLines < 0 {
		contextLines = 5
	}
	if contextLines > 50 {
		contextLines = 50
	}
	unlock := s.lockRoot(root)
	data, err := s.backend.Diff(root, repo, file, symbol, line, contextLines)
	unlock()
	if err != nil {
		s.writeBackendError(w, err)
		return
	}
	if r.Method == http.MethodHead {
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]interface{}{"ok": false, "error": "method not allowed"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]interface{}{"ok": false, "error": "cross-origin request rejected"})
		return
	}
	if !hasReqboard(root) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"ok": false, "error": "workspace not ready: " + root})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "read body: " + err.Error()})
		return
	}
	var msg map[string]interface{}
	if len(strings.TrimSpace(string(body))) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "empty action body"})
		return
	}
	if jerr := json.Unmarshal(body, &msg); jerr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "invalid action JSON: " + jerr.Error()})
		return
	}
	typ, _ := msg["type"].(string)
	if strings.TrimSpace(typ) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "missing action type"})
		return
	}
	if s.backend == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "webui backend is not configured"})
		return
	}
	unlock := s.lockRoot(root)
	res, aerr := s.backend.Action(root, msg)
	var snap map[string]interface{}
	var serr error
	if aerr == nil {
		snap, serr = s.snapshotFor(root)
	}
	unlock()
	if aerr != nil {
		s.writeBackendError(w, aerr)
		return
	}
	out := map[string]interface{}{
		"ok":   true,
		"type": typ,
	}
	if snap != nil {
		out["snapshot"] = snap
	}
	if serr != nil {
		// The mutation already committed. Report success and let the client
		// re-read the snapshot instead of surfacing a failure that invites a retry.
		out["snapshot_error"] = serr.Error()
	}
	if res != nil {
		if v, ok := res["toast"]; ok && v != nil && fmt.Sprint(v) != "" {
			out["toast"] = v
		}
		if v, ok := res["source_id"]; ok && v != nil && fmt.Sprint(v) != "" {
			out["source_id"] = v
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) writeBackendError(w http.ResponseWriter, err error) {
	var ae *ActionError
	if errors.As(err, &ae) {
		status := ae.Status
		if status < 400 || status > 599 {
			status = http.StatusBadRequest
		}
		payload := map[string]interface{}{
			"ok":    false,
			"error": ae.Message,
		}
		if ae.Detail != "" {
			payload["detail"] = ae.Detail
		}
		if ae.Data != nil {
			payload["data"] = ae.Data
		}
		writeJSON(w, status, payload)
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
		"ok":    false,
		"error": err.Error(),
	})
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

var (
	mdImageRe   = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(\s+"[^"]*")?\)`)
	htmlImageRe = regexp.MustCompile(`(?i)(<img\b[^>]*\bsrc\s*=\s*["'])([^"']+)(["'])`)
)

var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true, ".bmp": true,
}

func rewriteSnapshotImages(snap map[string]interface{}, root string) {
	root = normalizeRoot(root)
	reqDir := filepath.Join(root, reqboardDir)
	uris := map[string]string{}
	if prdMap, ok := snap["prd"].(map[string]interface{}); ok {
		rewriteBlocks(prdMap["blocks"], []string{reqDir, root}, root, uris)
	}
	if sources, ok := snap["sources"].([]interface{}); ok {
		for _, rawSource := range sources {
			sourceMap, ok := rawSource.(map[string]interface{})
			if !ok {
				continue
			}
			rewriteBlocks(sourceMap["blocks"], []string{filepath.Join(reqDir, "sources"), reqDir, root}, root, uris)
		}
	}
	snap["_imageUris"] = uris
}

func rewriteBlocks(rawBlocks interface{}, bases []string, root string, uris map[string]string) {
	blocks, ok := rawBlocks.([]interface{})
	if !ok {
		return
	}
	for _, rawBlock := range blocks {
		block, ok := rawBlock.(map[string]interface{})
		if !ok {
			continue
		}
		text, ok := block["text"].(string)
		if !ok || (!strings.Contains(text, "![") && !strings.Contains(strings.ToLower(text), "<img")) {
			continue
		}
		next := mdImageRe.ReplaceAllStringFunc(text, func(match string) string {
			sub := mdImageRe.FindStringSubmatch(match)
			if len(sub) < 3 {
				return match
			}
			if mapped, ok := mapImageSrc(sub[2], bases, root, uris); ok {
				title := ""
				if len(sub) >= 4 {
					title = sub[3]
				}
				return "![" + sub[1] + "](" + mapped + title + ")"
			}
			return match
		})
		next = htmlImageRe.ReplaceAllStringFunc(next, func(match string) string {
			sub := htmlImageRe.FindStringSubmatch(match)
			if len(sub) < 4 {
				return match
			}
			if mapped, ok := mapImageSrc(sub[2], bases, root, uris); ok {
				return sub[1] + mapped + sub[3]
			}
			return match
		})
		block["text"] = next
	}
}

func mapImageSrc(raw string, bases []string, root string, uris map[string]string) (string, bool) {
	src := strings.TrimSpace(raw)
	src = strings.Trim(src, "<>")
	if src == "" || strings.HasPrefix(strings.ToLower(src), "http://") ||
		strings.HasPrefix(strings.ToLower(src), "https://") ||
		strings.HasPrefix(strings.ToLower(src), "data:") ||
		strings.HasPrefix(strings.ToLower(src), "//") {
		return "", false
	}
	clean := src
	if i := strings.IndexAny(clean, "?#"); i >= 0 {
		clean = clean[:i]
	}
	if unescaped, err := url.PathUnescape(clean); err == nil {
		clean = unescaped
	}
	if clean == "" {
		return "", false
	}
	if !imageExts[strings.ToLower(filepath.Ext(clean))] {
		return "", false
	}
	rootAbs := normalizeRoot(root)
	rootEval, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		rootEval = rootAbs
	}
	var candidates []string
	if filepath.IsAbs(clean) {
		candidates = append(candidates, clean)
	} else {
		for _, base := range bases {
			if base == "" {
				continue
			}
			candidates = append(candidates, filepath.Join(base, clean))
		}
	}
	for _, cand := range candidates {
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rootAbs, abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		eval, err := filepath.EvalSymlinks(abs)
		if err != nil {
			continue
		}
		evalRel, err := filepath.Rel(rootEval, eval)
		if err != nil || evalRel == ".." || strings.HasPrefix(evalRel, ".."+string(filepath.Separator)) || filepath.IsAbs(evalRel) {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		parts := strings.Split(relSlash, "/")
		for i, part := range parts {
			parts[i] = url.PathEscape(part)
		}
		mapped := "./prd-assets/" + strings.Join(parts, "/")
		uris[raw] = mapped
		uris[mapped] = mapped
		return mapped, true
	}
	return "", false
}

func hasTraversal(raw string) bool {
	if raw == "" {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "%2e%2e") || strings.Contains(lower, "..%2f") || strings.Contains(lower, "%2f..") ||
		strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") {
		return true
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return true
	}
	if strings.ContainsRune(decoded, '\x00') || strings.Contains(decoded, "\\") {
		return true
	}
	for _, seg := range strings.Split(decoded, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func (s *Server) handlePRDAsset(w http.ResponseWriter, r *http.Request, root, rest string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if hasTraversal(r.URL.EscapedPath()) || hasTraversal(r.URL.Path) || hasTraversal(rest) {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		http.Error(w, "missing asset path", http.StatusBadRequest)
		return
	}
	clean := path.Clean("/" + rest)
	if clean == "/" {
		http.Error(w, "missing asset path", http.StatusBadRequest)
		return
	}
	rel := strings.TrimPrefix(clean, "/")
	if strings.HasPrefix(rel, "..") {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	rootAbs := normalizeRoot(root)
	rootEval, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		rootEval = rootAbs
	}
	target := filepath.Join(rootAbs, filepath.FromSlash(rel))
	abs, err := filepath.Abs(target)
	if err != nil || !within(rootAbs, abs) {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	eval, err := filepath.EvalSymlinks(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !within(rootEval, eval) {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	st, err := os.Stat(eval)
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if !imageExts[strings.ToLower(filepath.Ext(eval))] {
		http.Error(w, "unsupported asset type", http.StatusForbidden)
		return
	}
	f, err := os.Open(eval)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	ct := mime.TypeByExtension(filepath.Ext(eval))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, f)
}
