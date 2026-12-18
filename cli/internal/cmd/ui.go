package cmd

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"reqboard/internal/webui"
)

type webUIBackend struct{}

func (webUIBackend) Snapshot(root string) (map[string]interface{}, error) {
	data, e := BuildStatusSnapshot(root)
	if e != nil {
		return nil, toWebUIError(e)
	}
	return data, nil
}

func (webUIBackend) Action(root string, msg map[string]interface{}) (map[string]interface{}, error) {
	out, e := RunUIActionMessage(root, msg)
	if e != nil {
		return nil, toWebUIError(e)
	}
	return out, nil
}

func (webUIBackend) Diff(root, repo, file, symbol string, line, contextLines int) (map[string]interface{}, error) {
	data, e := BuildFileDiff(root, repo, file, symbol, line, contextLines)
	if e != nil {
		return nil, toWebUIError(e)
	}
	return data, nil
}

func toWebUIError(e *Error) error {
	if e == nil {
		return nil
	}
	status := http.StatusBadRequest
	if e.Code >= 400 && e.Code < 600 {
		status = e.Code
	}
	return &webui.ActionError{Status: status, Message: e.Msg, Detail: e.Text, Data: e.Data}
}

// NewWebUIBackend returns the in-process backend used by `reqboard ui`.
func NewWebUIBackend() webui.Backend { return webUIBackend{} }

func resolveUISSHHost(a *Args) string {
	host := strings.TrimSpace(a.Str("ssh-host"))
	if host != "" {
		return host
	}
	return strings.TrimSpace(os.Getenv("REQBOARD_SSH_HOST"))
}

func isLoopbackUIHost(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	switch strings.ToLower(h) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func normalizeUIAddr(addr string) (string, *Error) {
	raw := strings.TrimSpace(addr)
	if raw == "" {
		return "127.0.0.1:4318", nil
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", fail("invalid --addr %q: %v", raw, err)
	}
	if strings.TrimSpace(port) == "" {
		return "", fail("invalid --addr %q: missing port", raw)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return net.JoinHostPort("127.0.0.1", port), nil
	}
	if !isLoopbackUIHost(host) {
		return "", fail("reqboard ui 仅允许监听本机 loopback，远程访问请使用 SSH 端口转发或本机受控代理（收到 --addr %s）", raw)
	}
	return net.JoinHostPort(host, port), nil
}

func runUI(a *Args, rest []string) *Error {
	addr, ae := normalizeUIAddr(a.Str("addr"))
	if ae != nil {
		return ae
	}
	opts := webui.Options{
		Backend: NewWebUIBackend(),
		SSHHost: resolveUISSHHost(a),
	}

	var staticBoards []webui.Board
	for _, spec := range a.Strs("board") {
		id, root, ok := strings.Cut(spec, "=")
		id = strings.TrimSpace(id)
		root = strings.TrimSpace(root)
		if !ok || id == "" || root == "" {
			return fail("invalid --board %q (want <id>=<root>)", spec)
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return fail("resolve board root %q: %v", root, err)
		}
		staticBoards = append(staticBoards, webui.Board{ID: id, Root: abs, Name: filepath.Base(abs)})
	}
	cfgPath := strings.TrimSpace(a.Str("boards-config"))
	if cfgPath != "" {
		abs, err := filepath.Abs(cfgPath)
		if err != nil {
			return fail("resolve --boards-config %q: %v", cfgPath, err)
		}
		cfgPath = abs
	}

	if len(staticBoards) == 0 && cfgPath == "" {
		ctx, e := NewCtx(a)
		if e != nil {
			return e
		}
		opts.SingleRoot = ctx.Root
		opts.SingleID = "default"
	} else {
		opts.Boards = staticBoards
		opts.BoardsConfig = cfgPath
	}

	srv := webui.NewServer(opts)
	httpSrv := &http.Server{Addr: addr, Handler: srv}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fail("listen %s: %v", addr, err)
	}
	fmt.Printf("[REQBOARD UI] http://%s/\n", ln.Addr().String())

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	select {
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		return nil
	case serveErr := <-errCh:
		if serveErr != nil && serveErr != http.ErrServerClosed {
			return fail("serve %s: %v", addr, serveErr)
		}
		return nil
	}
}
