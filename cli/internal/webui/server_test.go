package webui_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"reqboard/internal/cmd"
	"reqboard/internal/model"
	"reqboard/internal/store"
	"reqboard/internal/testutil"
	"reqboard/internal/webui"
)

func initWorkspace(t *testing.T, root string) *store.Store {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.Init(root, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteFile("prd.md", []byte("## 1 功能\n\n- 支持创建节点\n")); err != nil {
		t.Fatal(err)
	}
	return s
}

func doJSON(t *testing.T, h http.Handler, method, target string, body interface{}) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if strings.HasPrefix(target, "/") {
		req.Host = "127.0.0.1:4318"
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]interface{}
	if strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

func snapshotNodes(t *testing.T, snap map[string]interface{}) []map[string]interface{} {
	t.Helper()
	dag, _ := snap["dag"].(map[string]interface{})
	raw, _ := dag["nodes"].([]interface{})
	out := make([]map[string]interface{}, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]interface{}); ok {
			out = append(out, m)
		}
	}
	return out
}

func TestSingleWorkspaceSnapshotActionAndIndex(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})

	// Index and embedded assets are served, with no inline scripts/handlers.
	rec, _ := doJSON(t, srv, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d: %s", rec.Code, rec.Body.String())
	}
	html := rec.Body.String()
	scriptTag := regexp.MustCompile(`(?i)<script\b[^>]*>`)
	for _, tag := range scriptTag.FindAllString(html, -1) {
		if !strings.Contains(strings.ToLower(tag), "src=") {
			t.Fatalf("inline script tag found: %s", tag)
		}
	}
	inlineHandler := regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	if inlineHandler.MatchString(html) {
		t.Fatal("index.html must not contain inline event handlers")
	}
	for _, banned := range []string{"diff-modal", "btn-agent", "btn-orch"} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html still contains IDE-only residue %q", banned)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-core.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET asset = %d", rec.Code)
	}
	coreJS := rec.Body.String()
	if strings.Contains(coreJS, "acquireVsCodeApi") {
		t.Fatal("board-core.js must not call acquireVsCodeApi")
	}
	if !strings.Contains(coreJS, "./api/snapshot") || !strings.Contains(coreJS, "./api/action") {
		t.Fatal("board-core.js must use relative API paths")
	}
	if strings.Contains(coreJS, "eval(") || strings.Contains(coreJS, "new Function") {
		t.Fatal("board-core.js must not use eval/new Function")
	}

	rec, snap := doJSON(t, srv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK || snap["ok"] != true {
		t.Fatalf("GET snapshot = %d %v", rec.Code, snap)
	}
	if snap["root"] != root {
		t.Fatalf("snapshot root = %v, want %s", snap["root"], root)
	}
	rec, ver1 := doJSON(t, srv, http.MethodGet, "/api/version", nil)
	if rec.Code != http.StatusOK || ver1["version"] == "" {
		t.Fatalf("GET version = %d %v", rec.Code, ver1)
	}

	// node.create
	rec, created := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.create", "title": "新功能节点", "scope": "mine",
	})
	if rec.Code != http.StatusOK || created["ok"] != true {
		t.Fatalf("node.create = %d %v", rec.Code, created)
	}
	snap, _ = created["snapshot"].(map[string]interface{})
	nodes := snapshotNodes(t, snap)
	if len(nodes) != 1 || nodes[0]["title"] != "新功能节点" {
		t.Fatalf("nodes after create = %v", nodes)
	}
	nodeID, _ := nodes[0]["id"].(string)

	// node.update
	rec, updated := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.update", "id": nodeID, "patch": map[string]interface{}{"title": "改名后的节点"},
	})
	if rec.Code != http.StatusOK || updated["ok"] != true {
		t.Fatalf("node.update = %d %v", rec.Code, updated)
	}
	snap, _ = updated["snapshot"].(map[string]interface{})
	if got := snapshotNodes(t, snap)[0]["title"]; got != "改名后的节点" {
		t.Fatalf("title after update = %v", got)
	}

	// undo restores the previous title.
	rec, undone := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{"type": "undo"})
	if rec.Code != http.StatusOK || undone["ok"] != true {
		t.Fatalf("undo = %d %v", rec.Code, undone)
	}
	snap, _ = undone["snapshot"].(map[string]interface{})
	if got := snapshotNodes(t, snap)[0]["title"]; got != "新功能节点" {
		t.Fatalf("title after undo = %v", got)
	}

	// mine node cannot jump directly to done via node.update.
	rec, rejected := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.update", "id": nodeID, "patch": map[string]interface{}{"status": "done"},
	})
	if rec.Code != http.StatusBadRequest || rejected["ok"] == true {
		t.Fatalf("direct done must be rejected, got %d %v", rec.Code, rejected)
	}
	rec, snap = doJSON(t, srv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("snapshot after reject = %d", rec.Code)
	}
	if got := snapshotNodes(t, snap)[0]["status"]; got == "done" {
		t.Fatalf("node status leaked to done: %v", got)
	}
	rec, ver2 := doJSON(t, srv, http.MethodGet, "/api/version", nil)
	if rec.Code != http.StatusOK || ver2["version"] == ver1["version"] {
		t.Fatalf("version did not change after writes: %v -> %v", ver1, ver2)
	}
}

func TestMultiWorkspaceHotReloadAndRoutes(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "alpha")
	rootB := filepath.Join(base, "beta")
	initWorkspace(t, rootA)
	initWorkspace(t, rootB)
	cfgPath := filepath.Join(base, "boards.json")
	writeCfg := func(content string) {
		if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	writeCfg(`{"boards":[{"id":"alpha","root":"` + rootA + `"}]}`)

	srv := webui.NewServer(webui.Options{
		Backend:      cmd.NewWebUIBackend(),
		BoardsConfig: cfgPath,
	})

	rec, health := doJSON(t, srv, http.MethodGet, "/health", nil)
	if rec.Code != http.StatusOK || health["service"] != "reqboard-ui" || health["ok"] != true {
		t.Fatalf("health = %d %v", rec.Code, health)
	}
	rec, boards := doJSON(t, srv, http.MethodGet, "/api/boards", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("api/boards = %d", rec.Code)
	}
	list, _ := boards["boards"].([]interface{})
	if len(list) != 1 || list[0].(map[string]interface{})["id"] != "alpha" {
		t.Fatalf("initial boards = %v", boards)
	}

	// Redirect /boards/<id> -> /boards/<id>/
	rec, _ = doJSON(t, srv, http.MethodGet, "/boards/alpha", nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/boards/alpha/" {
		t.Fatalf("redirect = %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec, _ = doJSON(t, srv, http.MethodGet, "/boards/alpha/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ReqBoard") {
		t.Fatalf("board index = %d", rec.Code)
	}
	rec, snap := doJSON(t, srv, http.MethodGet, "/boards/alpha/api/snapshot", nil)
	if rec.Code != http.StatusOK || snap["ok"] != true {
		t.Fatalf("board snapshot = %d %v", rec.Code, snap)
	}

	// Hot reload config with both board and requirements formats.
	writeCfg(`{"boards":[{"id":"alpha","root":"` + rootA + `"}],"requirements":[{"goal_id":"beta","root":"` + rootB + `","title":"Beta Board"}]}`)
	rec, boards = doJSON(t, srv, http.MethodGet, "/api/boards", nil)
	list, _ = boards["boards"].([]interface{})
	if len(list) != 2 {
		t.Fatalf("boards after hot reload = %v", boards)
	}
	foundBeta := false
	for _, item := range list {
		m := item.(map[string]interface{})
		if m["id"] == "beta" && m["name"] == "Beta Board" && m["ready"] == true {
			foundBeta = true
		}
	}
	if !foundBeta {
		t.Fatalf("beta board missing after hot reload: %v", boards)
	}
	rec, snap = doJSON(t, srv, http.MethodGet, "/boards/beta/api/snapshot", nil)
	if rec.Code != http.StatusOK || snap["ok"] != true {
		t.Fatalf("beta snapshot = %d %v", rec.Code, snap)
	}
}

func TestPRDAssetsRewriteAndTraversalBlocked(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	s := initWorkspace(t, root)
	if err := s.WriteFile("prd.md", []byte("## 1 图示\n\n![架构图](docs/pic.png)\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	if err := os.WriteFile(filepath.Join(root, "docs", "pic.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "secret.png"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "secret.png"), filepath.Join(root, "docs", "escape.png")); err != nil {
		t.Fatal(err)
	}

	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})
	rec, snap := doJSON(t, srv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("snapshot = %d %v", rec.Code, snap)
	}
	prdMap := snap["prd"].(map[string]interface{})
	blocks := prdMap["blocks"].([]interface{})
	rewritten := false
	for _, raw := range blocks {
		text, _ := raw.(map[string]interface{})["text"].(string)
		if strings.Contains(text, "./prd-assets/docs/pic.png") {
			rewritten = true
		}
	}
	if !rewritten {
		t.Fatalf("local PRD image path was not rewritten: %v", blocks)
	}
	uris, _ := snap["_imageUris"].(map[string]interface{})
	if uris["docs/pic.png"] != "./prd-assets/docs/pic.png" {
		t.Fatalf("_imageUris = %v", uris)
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/prd-assets/docs/pic.png", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Fatalf("served image = %d bytes=%v", rec.Code, rec.Body.Bytes())
	}

	for _, target := range []string{
		"/prd-assets/../secret.png",
		"/prd-assets/%2e%2e/secret.png",
		"/prd-assets/docs/../../secret.png",
		"/prd-assets/docs/escape.png",
	} {
		rec, _ := doJSON(t, srv, http.MethodGet, target, nil)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusBadRequest {
			t.Fatalf("traversal %q = %d, want 400/403", target, rec.Code)
		}
	}
}

func TestActionRejectsCrossOriginAndDecisionWithoutQuote(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})

	body := bytes.NewBufferString(`{"type":"node.create","title":"跨站节点"}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/api/action", body)
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin action = %d, want 403", rec.Code)
	}

	rec, created := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.create", "title": "来源节点", "scope": "mine",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d %v", rec.Code, created)
	}
	snap := created["snapshot"].(map[string]interface{})
	nodeID := snapshotNodes(t, snap)[0]["id"].(string)
	rec, rejected := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "ref.add", "nodeId": nodeID, "title": "空口拍板", "kind": "decision",
	})
	if rec.Code != http.StatusBadRequest || rejected["ok"] == true {
		t.Fatalf("decision without quote must be rejected: %d %v", rec.Code, rejected)
	}
}

func TestWebUIThemeAssets(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})

	rec, _ := doJSON(t, srv, http.MethodGet, "/assets/board.css", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board.css = %d", rec.Code)
	}
	css := rec.Body.String()
	for _, want := range []string{
		`html[data-theme="light"]`,
		`body.vscode-light`,
		`html[data-theme="dark"]`,
		`body.vscode-dark`,
		`--rb-bg: #ffffff`,
		`--rb-panel: #f8fafc`,
		`--rb-panel-2: #f1f5f9`,
		`--rb-fg: #0f172a`,
		`--rb-muted: #64748b`,
		`--rb-border: #e2e8f0`,
		`--rb-accent: #4f46e5`,
		`--rb-bg: #0f172a`,
		`--rb-panel: #1e293b`,
		`--rb-panel-2: #334155`,
		`--rb-fg: #e2e8f0`,
		`--rb-font-sans: "Ubuntu Mono", "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;`,
		`--rb-mono: "Ubuntu Mono", ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace;`,
		`font-family: var(--rb-font-sans);`,
		`font-size: 13.5px;`,
		`line-height: 1.5;`,
		`-webkit-font-smoothing: antialiased;`,
		`--rb-canvas-bg: #f8fafc;`,
		`--rb-canvas-bg: #0b0d12;`,
		`background-image: radial-gradient(var(--rb-canvas-dot) 1px, transparent 1px);`,
		`.hidden {`,
		`display: none !important;`,
		`.badge:empty,`,
		`#sel-node-badge:empty {`,
		`.prd-head-row {`,
		`.diff-filter .df-advanced.hidden,`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("board.css missing theme token %q", want)
		}
	}
	for _, banned := range []string{
		"--vscode-", "#1e1e1e", "#252526", "#2d2d30", "#3c3c3c", "#3a3d41",
	} {
		if strings.Contains(css, banned) {
			t.Fatalf("board.css still contains legacy dark fallback %q", banned)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-core.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board-core.js = %d", rec.Code)
	}
	coreJS := rec.Body.String()
	for _, want := range []string{
		`reqboard.theme`,
		`THEME_DEFAULT = 'light'`,
		`get('theme')`,
		`data-theme`,
		`vscode-light`,
		`vscode-dark`,
		`msg.type === 'reqboard.theme'`,
		`addEventListener('message'`,
	} {
		if !strings.Contains(coreJS, want) {
			t.Fatalf("board-core.js missing theme logic %q", want)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	html := rec.Body.String()
	scriptTag := regexp.MustCompile(`(?i)<script\b[^>]*>`)
	for _, tag := range scriptTag.FindAllString(html, -1) {
		if !strings.Contains(strings.ToLower(tag), "src=") {
			t.Fatalf("inline script tag found: %s", tag)
		}
	}
	inlineHandler := regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	if inlineHandler.MatchString(html) {
		t.Fatal("index.html must not contain inline event handlers")
	}
	for _, want := range []string{
		`id="external-dock" class="collapsed"`,
		`id="btn-dock-toggle"`,
		`id="btn-ext-canvas"`,
		`class="prd-head-row"`,
		`id="source-tabs" class="source-tabs"`,
		`id="coverage-badge" class="badge"`,
		`id="df-filter-toggle"`,
		`id="df-filter-dot"`,
		`id="df-advanced" class="df-advanced hidden"`,
		`id="df-exclude-tests"`,
		`id="df-only-mine"`,
		`id="df-include"`,
		`id="df-exclude"`,
		`id="df-apply"`,
		`id="df-reset"`,
		`id="dag-help-btn"`,
		`id="dag-help-popover"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html missing noise-reduction control %q", want)
		}
	}
	for _, banned := range []string{
		`id="dag-hint"`,
		`class="brand"`,
		`class="orch"`,
		`⚖`,
	} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html still contains removed clutter %q", banned)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-core.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board-core.js = %d", rec.Code)
	}
	coreNoiseJS := rec.Body.String()
	for _, want := range []string{
		`reqboard.dockCollapsed`,
		`readDockCollapsed`,
		`persistDockCollapsed`,
		`const orchLight = $('orch-light')`,
	} {
		if !strings.Contains(coreNoiseJS, want) {
			t.Fatalf("board-core.js missing noise-reduction logic %q", want)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-app.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board-app.js = %d", rec.Code)
	}
	appJS := rec.Body.String()
	for _, want := range []string{
		`df-filter-toggle`,
		`df-advanced`,
		`dag-help-btn`,
		`dag-help-popover`,
		`persistDockCollapsed(state.dockHidden)`,
	} {
		if !strings.Contains(appJS, want) {
			t.Fatalf("board-app.js missing noise-reduction logic %q", want)
		}
	}

	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-dock.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board-dock.js = %d", rec.Code)
	}
	dockJS := rec.Body.String()
	if strings.Contains(dockJS, `⚖`) {
		t.Fatal("board-dock.js still renders the scale glyph in the principles button")
	}
	for _, want := range []string{
		`约束 (${items.length})`,
		`'约束'`,
	} {
		if !strings.Contains(dockJS, want) {
			t.Fatalf("board-dock.js missing clean principles label %q", want)
		}
	}
}

func TestSSHHostSnapshotField(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)

	localSrv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})
	rec, localSnap := doJSON(t, localSrv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK || localSnap["ok"] != true {
		t.Fatalf("local snapshot = %d %v", rec.Code, localSnap)
	}
	if _, exists := localSnap["ui_ssh_host"]; exists {
		t.Fatalf("local snapshot must not include ui_ssh_host: %v", localSnap["ui_ssh_host"])
	}

	remoteSrv := webui.NewServer(webui.Options{
		Backend:    cmd.NewWebUIBackend(),
		SingleRoot: root,
		SSHHost:    "dev",
	})
	rec, remoteSnap := doJSON(t, remoteSrv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK || remoteSnap["ok"] != true {
		t.Fatalf("remote snapshot = %d %v", rec.Code, remoteSnap)
	}
	if remoteSnap["ui_ssh_host"] != "dev" {
		t.Fatalf("ui_ssh_host = %v, want dev", remoteSnap["ui_ssh_host"])
	}

}

func TestDiffAPISecurityHostGuardAndRoutes(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"svc/issue.go":  "package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc Unchanged() string {\n\treturn \"UNCHANGED_FULL_BODY_SENTINEL\"\n}\n",
		"svc/stable.go": "package svc\n\nfunc Stable() string {\n\treturn \"UNCHANGED_FULL_BODY_SENTINEL\"\n}\n",
	})
	s, err := store.Init(root, "demo", []model.Repo{repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteFile("prd.md", []byte("## 1 功能\n\n- 支持创建节点\n")); err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(root, "api", "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"new\"\n}\n\nfunc Unchanged() string {\n\treturn \"UNCHANGED_FULL_BODY_SENTINEL\"\n}\n")
	secret := filepath.Join(parent, "secret.go")
	if err := os.WriteFile(secret, []byte("package secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "api", "svc", "escape.go")); err != nil {
		t.Fatal(err)
	}

	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})
	rec, diff := doJSON(t, srv, http.MethodGet, "/api/diff?repo=api&file=svc/issue.go&symbol=CreateIssue&line=3", nil)
	if rec.Code != http.StatusOK || diff["ok"] != true {
		t.Fatalf("GET /api/diff = %d %v", rec.Code, diff)
	}
	if diff["repo"] != "api" || diff["file"] != "svc/issue.go" {
		t.Fatalf("unexpected diff identity: %v", diff)
	}
	if diff["focus_line"].(float64) != 3 || diff["added"].(float64) < 1 {
		t.Fatalf("unexpected diff stats: %v", diff)
	}
	hunks, _ := diff["hunks"].([]interface{})
	if len(hunks) == 0 {
		t.Fatalf("expected diff hunks, got %v", diff)
	}

	// Unchanged file must not leak full file content.
	rec, unchanged := doJSON(t, srv, http.MethodGet, "/api/diff?repo=api&file=svc/stable.go", nil)
	if rec.Code != http.StatusOK || unchanged["ok"] != true {
		t.Fatalf("unchanged diff = %d %v", rec.Code, unchanged)
	}
	if got, _ := unchanged["hunks"].([]interface{}); len(got) != 0 {
		t.Fatalf("unchanged file must have no hunks: %v", unchanged)
	}
	if strings.Contains(rec.Body.String(), "UNCHANGED_FULL_BODY_SENTINEL") {
		t.Fatal("unchanged file full content leaked via /api/diff")
	}

	for _, target := range []string{
		"/api/diff?repo=other&file=svc/issue.go",
		"/api/diff?repo=api&file=../outside.go",
		"/api/diff?repo=api&file=svc/../../secret.go",
		"/api/diff?repo=api&file=..%2f..%2fsecret.go",
		"/api/diff?repo=api&file=/etc/passwd",
		"/api/diff?repo=api&file=svc/escape.go",
		"/api/diff?repo=api",
		"/api/diff?file=svc/issue.go",
	} {
		rec, _ := doJSON(t, srv, http.MethodGet, target, nil)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Fatalf("unsafe diff %q = %d, want 400/403/404", target, rec.Code)
		}
	}

	// Multi-workspace route.
	multi := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), Boards: []webui.Board{{ID: "demo", Root: root}}})
	rec, multiDiff := doJSON(t, multi, http.MethodGet, "/boards/demo/api/diff?repo=api&file=svc/issue.go", nil)
	if rec.Code != http.StatusOK || multiDiff["ok"] != true {
		t.Fatalf("multi-workspace diff = %d %v", rec.Code, multiDiff)
	}

	// Host header DNS rebinding guard.
	req := httptest.NewRequest(http.MethodGet, "/api/diff?repo=api&file=svc/issue.go", nil)
	req.Host = "evil.example:4318"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad host = %d, want 403", rec.Code)
	}
	for _, host := range []string{"localhost:4318", "127.0.0.1:4318", "[::1]:4318"} {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback host %q = %d, want 200", host, rec.Code)
		}
	}
}

func TestDiffPopupAssetAndCSP(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})
	rec, _ := doJSON(t, srv, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("CSP missing script-src self: %q", csp)
	}
	html := rec.Body.String()
	if !strings.Contains(html, "./assets/board-diff.js") {
		t.Fatal("index.html must load board-diff.js")
	}
	inlineHandler := regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	if inlineHandler.MatchString(html) {
		t.Fatal("index.html must not contain inline event handlers")
	}
	rec, _ = doJSON(t, srv, http.MethodGet, "/assets/board-diff.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET board-diff.js = %d", rec.Code)
	}
	js := rec.Body.String()
	for _, want := range []string{"./api/diff", "在 IDE 中打开", "Unified", "Split", "truncated"} {
		if !strings.Contains(js, want) {
			t.Fatalf("board-diff.js missing %q", want)
		}
	}
	if strings.Contains(js, "eval(") || strings.Contains(js, "new Function") {
		t.Fatal("board-diff.js must not use eval/new Function")
	}
}
