// Package cmd implements the reqboard command line surface.
package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/store"
)

// Version is the CLI version string (injectable via -ldflags).
var Version = "0.6.0"

// Error is a CLI failure with an exit code and optional structured payload.
type Error struct {
	Code   int
	Msg    string
	Text   string
	Data   interface{}
	Silent bool
}

func (e *Error) Error() string { return e.Msg }

func fail(format string, args ...interface{}) *Error {
	return &Error{Code: 1, Msg: fmt.Sprintf(format, args...)}
}

// Args is a tiny interspersed flag parser (stdlib flag stops at the first
// positional argument, which is hostile for `node update <id> --title x`).
type Args struct {
	pos   []string
	flags map[string][]string
	out   io.Writer
}

var boolFlags = map[string]bool{
	"json": true, "all": true, "pass": true, "request-changes": true,
	"force-human": true, "auto": true, "replace": true, "help": true,
	"undo": true, "strict": true, "merge": true,
	"allow-unknown-refs": true, "no-layout": true, "force": true,
	"reset-attempts": true, "auto-layout": true, "unmock-downstream": true,
	"all-symbols": true, "keep-status": true, "mark-stale": true, "include-external": true,
	"redefine":         true,
	"replace-evidence": true,
	"unmapped":         true, "neighbors": true, "history": true,
	"reinit-anchors": true, "broken": true, "all-authors": true, "include-ignored": true, "clear": true, "compact": true,
}

// looksLikeFlag reports whether tok is formatted like a CLI flag (`--foo` or
// `--foo=bar`) rather than an arbitrary string value such as `-- some note` or
// `---`.
func looksLikeFlag(tok string) bool {
	if !strings.HasPrefix(tok, "--") || len(tok) <= 2 {
		return false
	}
	name, _, _ := strings.Cut(tok[2:], "=")
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 && !(r >= 'a' && r <= 'z') {
			return false
		}
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

// ParseArgs parses flags and positionals in any order.
func ParseArgs(args []string) *Args {
	a := &Args{flags: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			a.pos = append(a.pos, args[i+1:]...)
			break
		}
		if tok == "-h" || tok == "-help" {
			a.flags["help"] = append(a.flags["help"], "true")
			continue
		}
		if !looksLikeFlag(tok) {
			a.pos = append(a.pos, tok)
			continue
		}
		body := strings.TrimPrefix(tok, "--")
		key, val, hasVal := strings.Cut(body, "=")
		if !hasVal {
			if boolFlags[key] {
				val = "true"
			} else if i+1 < len(args) && !looksLikeFlag(args[i+1]) && args[i+1] != "--" {
				val = args[i+1]
				i++
			} else {
				val = "true"
			}
		}
		a.flags[key] = append(a.flags[key], val)
	}
	return a
}

// Bool reports whether a flag is present/truthy.
func (a *Args) Bool(name string) bool {
	vs, ok := a.flags[name]
	if !ok || len(vs) == 0 {
		return false
	}
	v := strings.ToLower(vs[len(vs)-1])
	return v == "" || v == "true" || v == "1" || v == "yes"
}

// Has reports whether a flag was supplied at all.
func (a *Args) Has(name string) bool {
	_, ok := a.flags[name]
	return ok
}

// Str returns the last value of a flag.
func (a *Args) Str(name string) string {
	vs, ok := a.flags[name]
	if !ok || len(vs) == 0 {
		return ""
	}
	return vs[len(vs)-1]
}

// Strs returns all values of a repeatable flag.
func (a *Args) Strs(name string) []string {
	return a.flags[name]
}

// Int parses an int flag with a default.
func (a *Args) Int(name string, def int) int {
	s := a.Str(name)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// Pos returns positional arguments.
func (a *Args) Pos() []string { return a.pos }

// Ctx is shared command context.
type Ctx struct {
	Root  string
	Store *store.Store
	JSON  bool
	Actor string
	Out   io.Writer
}

// NewCtx opens an existing workspace.
func NewCtx(a *Args) (*Ctx, *Error) {
	jsonOut := a.Bool("json")
	actor := a.Str("actor")
	if actor == "" {
		actor = "agent"
	}
	switch actor {
	case "human", "agent", "cli", "planner", "orchestrator", "worker":
	default:
		return nil, fail("invalid --actor %q (human|agent|cli)", actor)
	}
	root := a.Str("root")
	var err error
	if root == "" {
		wd, _ := os.Getwd()
		root, err = store.Find(wd)
		if err != nil {
			return nil, &Error{Code: 1, Msg: err.Error(), Text: err.Error() + "\n  -> 在需求 worktree 根目录运行，或 `reqboard init --root <dir>`"}
		}
	} else {
		root, err = filepath.Abs(normalizeRoot(root))
		if err != nil {
			return nil, fail("%v", err)
		}
		if _, statErr := os.Stat(root); statErr != nil {
			return nil, fail("root not found: %s", root)
		}
	}
	s, err := store.Open(root)
	if err != nil {
		return nil, &Error{Code: 1, Msg: err.Error()}
	}
	return &Ctx{Root: root, Store: s, JSON: jsonOut, Actor: actor, Out: a.out}, nil
}

func normalizeRoot(root string) string {
	clean := filepath.Clean(root)
	if filepath.Base(clean) == store.DirName {
		return filepath.Dir(clean)
	}
	return clean
}

// Emit prints text or JSON.
func (c *Ctx) Emit(text string, data interface{}) {
	w := c.Out
	if w == nil {
		w = os.Stdout
	}
	if c.JSON {
		out, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			fmt.Fprintf(w, "{\"ok\":false,\"error\":%q}\n", err.Error())
			return
		}
		fmt.Fprintln(w, string(out))
		return
	}
	if text != "" {
		fmt.Fprint(w, text)
		if !strings.HasSuffix(text, "\n") {
			fmt.Fprintln(w)
		}
	}
}

// SaveDAG persists a mutated DAG with a revision bump and event.
func (c *Ctx) SaveDAG(d *model.DAG, action, nodeID, detail string) *Error {
	d.Touch()
	if err := c.Store.SaveDAG(d); err != nil {
		return fail("save dag.json: %v", err)
	}
	_ = c.Store.AppendEvent(store.Event{Actor: c.Actor, Action: action, NodeID: nodeID, Detail: detail})
	return nil
}

// SaveBindings persists bindings.json.
func (c *Ctx) SaveBindings(b *model.Bindings, action, nodeID, detail string) *Error {
	if err := c.Store.SaveBindings(b); err != nil {
		return fail("save bindings.json: %v", err)
	}
	_ = c.Store.AppendEvent(store.Event{Actor: c.Actor, Action: action, NodeID: nodeID, Detail: detail})
	return nil
}

// WithLock runs a read-modify-write under flock.
func (c *Ctx) WithLock(fn func() *Error) *Error {
	var out *Error
	err := c.Store.WithLock(func() error {
		out = fn()
		return nil
	})
	if err != nil {
		return fail("lock .reqboard: %v", err)
	}
	return out
}

// Main is the CLI entrypoint. It returns a process exit code.
func Main(argv []string) int {
	if len(argv) == 0 {
		fmt.Print(usage())
		return 0
	}
	if argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Print(usage())
		return 0
	}
	if argv[0] == "--version" || argv[0] == "-version" || argv[0] == "-v" {
		fmt.Printf("reqboard %s\n", Version)
		return 0
	}

	cmd := argv[0]
	rest := argv[1:]
	a := ParseArgs(rest)
	if a.Bool("help") {
		fmt.Print(subcommandHelp(cmd, a.Pos()))
		return 0
	}
	jsonOut := a.Bool("json")

	err := dispatchCommand(cmd, a, rest)

	if err == nil {
		return 0
	}
	if err.Silent {
		// The handler already emitted its report (e.g. check with violations).
	} else if jsonOut {
		payload := map[string]interface{}{
			"ok":    false,
			"error": err.Msg,
			"code":  err.Code,
		}
		if err.Data != nil {
			payload["data"] = err.Data
		}
		out, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(out))
	} else {
		if err.Text != "" {
			fmt.Fprintln(os.Stderr, strings.TrimRight(err.Text, "\n"))
		} else {
			fmt.Fprintln(os.Stderr, "[REQBOARD ERROR] "+err.Msg)
		}
	}
	if err.Code == 0 {
		return 1
	}
	return err.Code
}

func dispatchCommand(cmd string, a *Args, rest []string) *Error {
	switch cmd {
	case "init":
		return runInit(rest)
	case "repo":
		return runRepo(a, rest)
	case "prd":
		return runPRD(a, rest)
	case "source":
		return runSource(a, rest)
	case "ref":
		return runRef(a, rest)
	case "constraint":
		return runConstraint(a, rest)
	case "prompt":
		return runPrompt(a, rest)
	case "settle":
		return runSettle(a, rest)
	case "ui-action":
		return runUIAction(a, rest)
	case "plan":
		return runPlan(a, rest)
	case "node":
		return runNode(a, rest)
	case "edge":
		return runEdge(a, rest)
	case "claim":
		return runClaim(a, rest)
	case "bind":
		return runBind(a, rest)
	case "unbind":
		return runUnbind(a, rest)
	case "propose":
		return runPropose(a, rest)
	case "mock":
		return runMock(a, rest)
	case "check":
		return runCheck(a, rest)
	case "diff":
		return runDiff(a, rest)
	case "review-pack":
		return runReviewPack(a, rest)
	case "done":
		return runDone(a, rest)
	case "fingerprint":
		return runFingerprint(a, rest)
	case "dispatch":
		return runDispatch(a, false)
	case "dispatch-preview":
		return runDispatch(a, true)
	case "status":
		return runStatus(a, rest)
	case "ui":
		return runUI(a, rest)
	case "summary":
		return runSummary(a, rest)
	case "filter":
		return runFilter(a, rest)
	case "layout":
		return runLayout(a, rest)
	case "undo":
		return runUndo(a, rest)
	case "redo":
		return runRedo(a, rest)
	case "todo":
		return runTodo(a, rest)
	case "version":
		return runVersion(a)
	default:
		return &Error{Code: 2, Msg: fmt.Sprintf("unknown command %q", cmd), Text: usage()}
	}
}

func usage() string {
	return `reqboard — 本地需求控制面 CLI

用法:
  reqboard init [--root <dir>] [--name <name>] [--repo <name=path:base>...]
  reqboard repo list | repo add --name <n> --path <dir> [--base <ref>] | repo remove <name> [--force]
  reqboard prd init <src.md|-> [--reinit-anchors] | prd sync <new.md|-> | prd show [<anchor>...] [--unmapped] | prd search <keyword> [--include-ignored] | prd ignore <anchor...> [--undo]
    # 增量更新用 prd sync（自动保留旧锚点）；重建全部锚点需显式 --reinit-anchors。
  reqboard source add <file.md|-> --id <slug> [--title "..."] [--kind doc|meeting|chat|spec] [--url "https://..."]
  reqboard source add --text "粘贴的会议纪要/群聊拍板" --id <slug> [--title "..."] [--kind ...]
  reqboard source sync <id> <new_file.md> | source list [--json] | source remove <id> [--force]
  reqboard ref add <node_id> --title "..." [--kind url|meeting|decision|chat] [--url "https://..."] [--quote "..."]
    # --kind decision 为拍板结论（claim/review-pack 置顶覆写旧口径）；普通参考用 url|meeting|chat。
  reqboard ref remove <node_id> <ref_id>
  reqboard constraint list [--scope global|partial] [--node <id>] | add --rule "<路径>" (--avoid "<剪枝>" | --forbid <glob,...>) [--node <id,...>] [--tag <t,...>] | update <id> ... | remove <id> | set --json-file <file|->
    # 路径剪枝约束（全局≤8 / 总≤24，须含 --avoid 或 --forbid）；业务拍板请走 ref add --kind decision。
  reqboard plan import <plan.json> [--replace] [--no-layout] [--allow-unknown-refs]
  reqboard plan patch <file.json|-> [--allow-unknown-refs]   # 单锁原子批量改图；一次 undo 整批回滚
  reqboard node list|show|add|update|clear-stale|merge|deprecate|delete|approve|reject|review|fail ...
  reqboard node clear-stale <id1> [<id2>...] | --all-clean   # 批量清除需重核（stale）标记（1 步可 undo）
  reqboard node merge <from1> [<from2>...] --into <target> [--title "..."] [--description "..."]   # 无损合并节点、decision 拍板、批注、bindings 与外边（1 步可 undo）
  reqboard node show <id1> [<id2> ...] [--neighbors] [--history] [--json]   # 支持逗号分隔与批量
  reqboard node review <id> --pass | --request-changes --note ... | --resolve <rv-id,...> | --move <rv-id,...> --to <node_id>
  reqboard edge add|update|remove ...
  reqboard claim <id> [--session <sid>] [--lease <repo:glob>...] [--out <file>]
  reqboard bind <id> --repo <r> --file <f> [--file <f2>...] --symbol <s1[,s2]> [--symbol <s3>...] [--partial <hint>] [--role impl|mock|test|helper] --why <reason> [--session <sid>] [--keep-status] [--mark-stale]
  reqboard bind <id> --repo <r> --file <f> [--file <f2>...] --all-symbols [--keep-status] [--mark-stale] [--role impl|mock|test|helper] --why <reason>
    # 多文件仅支持配合 --all-symbols；按文件/符号精细批处理用 reqboard bind --batch -。
    # 已 done（非 hold）mine 节点同步本需求内归属须同时带 --keep-status --mark-stale：保持 done、不写 done 事件并自动标 stale 交独立复核。
  reqboard bind --batch <spec.json|->   # 单次 flock 原子执行 unbind_broken → unbind → bind 多节点批处理
  reqboard unbind <binding-id> [<binding-id> ...] [--json]   # 支持逗号分隔
  reqboard unbind --broken [--node <node-id>] [--json]       # 一键清理失效绑定（仅 BrokenBindings）
  reqboard propose --from <id> --prd-ref <p:x> --title <t> --reason <r>
  reqboard mock add|resolve <id> --desc <d> [--edge <eid>]
  reqboard check [--node <id> | --all] [--all-authors] [--json]
  reqboard diff --repo <r> --file <f> [--symbol <s>] [--line <n>] [--context <n>] [--json]
  reqboard review-pack <id> [--out <file>] [--json]
  reqboard done <id> [--evidence <e>...] [--replace-evidence] [--force] [--unmock-downstream]
  reqboard fingerprint <id> [--json]   # 计算验收结论可用的 code_fingerprint
  reqboard prompt list [--scope workspace|node] [--json] | prompt render <action> [--node <id>] [--json]
  reqboard dispatch [--max-parallel N] [--session <sid>] [--prepare-dir <dir>] [--compact] [--json]
  reqboard dispatch-preview [--max-parallel N] [--session <sid>] [--compact] [--json]   # 只读预览，拒绝 --prepare-dir
  reqboard settle --batch <spec.json|-> [--json]   # 单锁原子回收：unbind/bind → 4 门禁验收(done 或 implemented) → review/fail
  reqboard status [--compact] [--json]
  reqboard ui [--addr 127.0.0.1:4318] [--board <id>=<root>...] [--boards-config <json>] [--ssh-host <host>]
  reqboard filter show [--json]
  reqboard filter set [--include <comma-globs>] [--exclude <comma-globs>] [--exclude-tests=true|false] [--only-mine=true|false] [--authors <comma-list>] [--reset]
  reqboard todo add "<title>" [--kind ddl|gateway|flag|other] [--blocks <n1,n2,...>] [--note "..."] [--tag block-start]
  reqboard todo list [--json]
  reqboard layout [--auto] [--include-external]
  reqboard version [--json]
  reqboard undo | redo

提示: 运行 reqboard <子命令> --help 查看详细参数（如 reqboard node update --help）。

所有命令支持 --json；写操作自动 flock + 原子 rename + events.jsonl 追加；
每次写 dag.json / bindings.json / config.json / prd.md 前自动记录 .reqboard/.undo 快照（最多 20 步）。
`
}

func (c *Ctx) event(action, nodeID, detail string) store.Event {
	return store.Event{Actor: c.Actor, Action: action, NodeID: nodeID, Detail: detail}
}

func runVersion(a *Args) *Error {
	if a.Bool("json") {
		out, _ := json.MarshalIndent(map[string]interface{}{"ok": true, "version": Version}, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	fmt.Printf("reqboard %s\n", Version)
	return nil
}
