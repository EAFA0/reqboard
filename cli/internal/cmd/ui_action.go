package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// execCLIInProcess runs a CLI subcommand in the current process while keeping
// all write-path guards (node update / done / ref add) intact.
func execCLIInProcess(root string, argv []string) *Error {
	if len(argv) == 0 {
		return nil
	}
	sub := argv[0]
	rest := append([]string{"--root", root}, argv[1:]...)
	a := ParseArgs(rest)
	a.out = io.Discard
	return dispatchCommand(sub, a, rest)
}

func buildActionCLIArgs(root, typ string, msg map[string]interface{}) ([]string, string, string, error) {
	switch typ {
	case "refresh":
		return nil, "", "", nil
	case "filter.update":
		if boolField(msg, "reset") {
			return []string{"filter", "set", "--reset", "--actor", "human"}, "Diff 过滤已重置", "", nil
		}
		args := []string{"filter", "set", "--actor", "human"}
		if _, ok := msg["excludeTests"]; ok {
			args = append(args, "--exclude-tests", strconv.FormatBool(boolField(msg, "excludeTests")))
		}
		if _, ok := msg["onlyMyCommits"]; ok {
			args = append(args, "--only-mine", strconv.FormatBool(boolField(msg, "onlyMyCommits")))
		}
		if _, ok := msg["includeGlobs"]; ok {
			args = append(args, "--include", strings.Join(strSliceField(msg, "includeGlobs"), ","))
		}
		if _, ok := msg["ignoreGlobs"]; ok {
			args = append(args, "--exclude", strings.Join(strSliceField(msg, "ignoreGlobs"), ","))
		}
		return args, "Diff 过滤已写入 config.json", "", nil
	case "source.add":
		title := strings.TrimSpace(strField(msg, "title"))
		text := strField(msg, "text")
		localPath := strings.TrimSpace(strField(msg, "path"))
		kind := strField(msg, "kind")
		if kind == "" {
			kind = "doc"
		}
		linkURL := strings.TrimSpace(strField(msg, "url"))
		if localPath != "" {
			if !filepath.IsAbs(localPath) {
				localPath = filepath.Join(root, localPath)
			}
			if title == "" {
				base := filepath.Base(localPath)
				title = strings.TrimSuffix(base, filepath.Ext(base))
			}
			if title == "" {
				title = "补充来源"
			}
			id := makeSourceSlug(title)
			args := []string{"source", "add", localPath, "--id", id, "--title", title, "--kind", kind, "--actor", "human"}
			if linkURL != "" {
				args = append(args, "--url", linkURL)
			}
			return args, "补充来源已导入：" + id, id, nil
		}
		if strings.TrimSpace(text) == "" && linkURL != "" {
			fetched, ferr := fetchSourceURL(linkURL)
			if ferr != nil {
				return nil, "", "", fmt.Errorf("拉取 URL 来源失败: %v", ferr)
			}
			text = fetched
		}
		if title == "" {
			return nil, "", "", fmt.Errorf("补充来源标题不能为空")
		}
		if strings.TrimSpace(text) == "" {
			return nil, "", "", fmt.Errorf("补充来源正文不能为空")
		}
		id := makeSourceSlug(title)
		args := []string{"source", "add", "--text", text, "--id", id, "--title", title, "--kind", kind, "--actor", "human"}
		if linkURL != "" {
			args = append(args, "--url", linkURL)
		}
		return args, "补充来源已保存：" + id, id, nil
	case "ref.add":
		title := strings.TrimSpace(strField(msg, "title"))
		if title == "" {
			return nil, "", "", fmt.Errorf("依据标题不能为空")
		}
		kind := strField(msg, "kind")
		if kind == "" {
			kind = "decision"
		}
		args := []string{"ref", "add", strField(msg, "nodeId"), "--title", title, "--kind", kind, "--actor", "human"}
		if u := strings.TrimSpace(strField(msg, "url")); u != "" {
			args = append(args, "--url", u)
		}
		if q := strings.TrimSpace(strField(msg, "quote")); q != "" {
			args = append(args, "--quote", q)
		}
		return args, "外部依据已添加", "", nil
	case "ref.remove":
		return []string{"ref", "remove", strField(msg, "nodeId"), strField(msg, "refId"), "--actor", "human"}, "外部依据已删除", "", nil
	case "constraint.save":
		rawList := msg["constraints"]
		if rawList == nil {
			return []string{"constraint", "set", "--clear", "--actor", "human"}, "约束已清空（支持 Ctrl+Z 撤销）", "", nil
		}
		encoded, merr := json.Marshal(rawList)
		if merr != nil {
			return nil, "", "", fmt.Errorf("序列化约束失败: %v", merr)
		}
		if strings.TrimSpace(string(encoded)) == "[]" || strings.TrimSpace(string(encoded)) == "null" {
			return []string{"constraint", "set", "--clear", "--actor", "human"}, "约束已清空（支持 Ctrl+Z 撤销）", "", nil
		}
		return []string{"constraint", "set", "--json-data", string(encoded), "--actor", "human"}, "约束已保存（支持 Ctrl+Z 撤销）", "", nil
	case "todo.add":
		title := strings.TrimSpace(strField(msg, "title"))
		if title == "" {
			return nil, "", "", fmt.Errorf("TODO 标题不能为空")
		}
		kind := strField(msg, "kind")
		if kind == "" {
			kind = "other"
		}
		args := []string{"todo", "add", title, "--kind", kind, "--actor", "human"}
		if note := strings.TrimSpace(strField(msg, "note")); note != "" {
			args = append(args, "--note", note)
		}
		blocks := strSliceField(msg, "blocks")
		if len(blocks) > 0 {
			args = append(args, "--blocks", strings.Join(blocks, ","))
			return args, fmt.Sprintf("TODO 已创建并阻塞 %d 个下游节点", len(blocks)), "", nil
		}
		return args, "TODO 已创建", "", nil
	case "node.create":
		title := strings.TrimSpace(strField(msg, "title"))
		if title == "" {
			title = "新功能点"
		}
		args := []string{"node", "add", "--title", title, "--actor", "human"}
		if sc := strField(msg, "scope"); sc != "" {
			args = append(args, "--scope", sc)
		}
		if desc := strings.TrimSpace(strField(msg, "description")); desc != "" {
			args = append(args, "--description", desc)
		}
		for _, r := range strSliceField(msg, "prdRefs") {
			args = append(args, "--prd-ref", r)
		}
		if x, ok := numField(msg, "x"); ok {
			args = append(args, "--x", strconv.FormatFloat(x, 'f', -1, 64))
		}
		if y, ok := numField(msg, "y"); ok {
			args = append(args, "--y", strconv.FormatFloat(y, 'f', -1, 64))
		}
		return args, "节点已创建（直写 dag.json）", "", nil
	case "node.update":
		args := []string{"node", "update", strField(msg, "id"), "--actor", "human"}
		p, _ := msg["patch"].(map[string]interface{})
		if p == nil {
			return nil, "", "", nil
		}
		for _, field := range []struct{ key, flag string }{
			{"title", "--title"}, {"description", "--description"}, {"summary", "--summary"},
			{"scope", "--scope"}, {"status", "--status"},
		} {
			if _, ok := p[field.key]; ok {
				args = append(args, field.flag, strField(p, field.key))
			}
		}
		if _, ok := p["hold"]; ok {
			args = append(args, "--hold", strconv.FormatBool(boolField(p, "hold")))
		}
		if _, ok := p["stale"]; ok {
			args = append(args, "--stale", strconv.FormatBool(boolField(p, "stale")))
		}
		if boolField(p, "reset_attempts") {
			args = append(args, "--reset-attempts")
		}
		if _, ok := p["tags"]; ok {
			tags := strSliceField(p, "tags")
			if len(tags) == 0 {
				args = append(args, "--tag", "")
			} else {
				for _, t := range tags {
					args = append(args, "--tag", t)
				}
			}
		}
		if _, ok := p["prd_refs"]; ok {
			refs := strSliceField(p, "prd_refs")
			if len(refs) == 0 {
				args = append(args, "--prd-ref", "")
			} else {
				for _, r := range refs {
					args = append(args, "--prd-ref", r)
				}
			}
		}
		if x, ok := numField(p, "x"); ok {
			args = append(args, "--x", strconv.FormatFloat(x, 'f', -1, 64))
		}
		if y, ok := numField(p, "y"); ok {
			args = append(args, "--y", strconv.FormatFloat(y, 'f', -1, 64))
		}
		if len(args) <= 5 {
			return nil, "", "", nil
		}
		return args, "节点已更新（直写 dag.json）", "", nil
	case "node.clear_stale":
		args := []string{"node", "clear-stale"}
		if ids := strSliceField(msg, "ids"); len(ids) > 0 {
			args = append(args, ids...)
		} else if boolField(msg, "allClean") {
			args = append(args, "--all-clean")
		} else {
			return nil, "", "", fmt.Errorf("node.clear_stale requires ids or allClean")
		}
		args = append(args, "--actor", "human")
		return args, "已批量清除需重核标记（Ctrl+Z 可一步撤销）", "", nil
	case "node.deprecate":
		return []string{"node", "deprecate", strField(msg, "id"), "--reason", strField(msg, "reason"), "--actor", "human"}, "节点已标为废弃", "", nil
	case "node.delete":
		args := []string{"node", "delete", strField(msg, "id"), "--actor", "human"}
		if boolField(msg, "force") {
			args = append(args, "--force")
			return args, "节点与 bindings 已强制删除（Ctrl+Z 可撤销）", "", nil
		}
		return args, "节点已删除（Ctrl+Z 可撤销）", "", nil
	case "binding.unbind":
		ids := strSliceField(msg, "ids")
		if len(ids) == 0 {
			return nil, "", "", fmt.Errorf("binding.unbind requires ids")
		}
		args := append([]string{"unbind"}, ids...)
		args = append(args, "--actor", "human")
		return args, fmt.Sprintf("已移除 %d 条无 Diff 挂载（Ctrl+Z 可一步撤销）", len(ids)), "", nil
	case "undo":
		return []string{"undo", "--actor", "human"}, "已撤销 1 步", "", nil
	case "redo":
		return []string{"redo", "--actor", "human"}, "已重做 1 步", "", nil
	case "node.approve":
		return []string{"node", "approve", strField(msg, "id"), "--actor", "human"}, "节点已批准", "", nil
	case "node.reject":
		return []string{"node", "reject", strField(msg, "id"), "--reason", strField(msg, "reason"), "--actor", "human"}, "节点已驳回", "", nil
	case "node.review":
		flag := "--request-changes"
		toast := "节点已打回"
		if boolField(msg, "pass") {
			flag = "--pass"
			toast = "Review 通过"
		}
		args := []string{"node", "review", strField(msg, "id"), flag, "--actor", "human"}
		if note := strField(msg, "note"); note != "" {
			args = append(args, "--note", note)
		}
		if target := strField(msg, "target"); target != "" {
			args = append(args, "--target", target)
		}
		return args, toast, "", nil
	case "node.fail":
		errMsg := strField(msg, "error")
		if errMsg == "" {
			errMsg = "worker failed"
		}
		return []string{"node", "fail", strField(msg, "id"), "--error", errMsg}, "节点已记录失败", "", nil
	case "edge.add":
		kind := strField(msg, "kind")
		if kind == "" {
			kind = "hard"
		}
		args := []string{"edge", "add", "--from", strField(msg, "from"), "--to", strField(msg, "to"), "--kind", kind, "--actor", "human"}
		if note := strField(msg, "note"); note != "" {
			args = append(args, "--note", note)
		}
		return args, "依赖边已新增", "", nil
	case "edge.update":
		args := []string{"edge", "update", strField(msg, "id"), "--actor", "human"}
		if _, ok := msg["kind"]; ok {
			args = append(args, "--kind", strField(msg, "kind"))
		}
		if _, ok := msg["note"]; ok {
			args = append(args, "--note", strField(msg, "note"))
		}
		return args, "依赖边已更新", "", nil
	case "source.remove":
		id := strings.TrimSpace(strField(msg, "id"))
		if id == "" {
			return nil, "", "", fmt.Errorf("缺少补充来源 id")
		}
		args := []string{"source", "remove", id, "--actor", "human"}
		if boolField(msg, "force") {
			args = append(args, "--force")
		}
		return args, "补充来源已删除：" + id, "", nil
	case "edge.remove":
		return []string{"edge", "remove", strField(msg, "id"), "--actor", "human"}, "依赖边已删除", "", nil
	case "prd.ignore":
		args := []string{"prd", "ignore", strField(msg, "anchor"), "--actor", "human"}
		if boolField(msg, "undo") {
			args = append(args, "--undo")
		}
		return args, "PRD 忽略状态已更新", "", nil
	case "layout":
		args := []string{"layout", "--actor", "human"}
		if boolField(msg, "includeExternal") {
			args = append(args, "--include-external")
			return args, "全图模式：外部/协作者/TODO 已排到最左列", "", nil
		}
		return args, "已按自然拓扑深度重新排版", "", nil
	case "done":
		args := []string{"done", strField(msg, "id"), "--actor", "human"}
		if boolField(msg, "unmock") {
			args = append(args, "--unmock-downstream")
		}
		return args, "节点已标记 Done", "", nil
	default:
		return nil, "", "", fmt.Errorf("unsupported action type %q", typ)
	}
}

func fetchSourceURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("只接受 http(s) URL")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(u.String())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const maxBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxBytes {
		return "", fmt.Errorf("内容超过 4MB 上限")
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "", fmt.Errorf("返回内容为空")
	}
	return text, nil
}

func makeSourceSlug(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "src"
	}
	return fmt.Sprintf("%s-%s", base, strconv.FormatInt(time.Now().UnixNano()%1000000, 36))
}

func strField(m map[string]interface{}, k string) string {
	v, ok := m[k]
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func boolField(m map[string]interface{}, k string) bool {
	v, ok := m[k]
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return parseBool(fmt.Sprint(v), false)
}

func numField(m map[string]interface{}, k string) (float64, bool) {
	v, ok := m[k]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	default:
		f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		return f, err == nil
	}
}

func strSliceField(m map[string]interface{}, k string) []string {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	switch raw := v.(type) {
	case []interface{}:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.Split(raw, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// RunUIActionMessage executes one board action in-process against root and
// returns the structured result (toast/source_id). Every write is delegated to
// the canonical CLI command so latest node/done/ref gates apply unchanged.
func RunUIActionMessage(root string, msg map[string]interface{}) (map[string]interface{}, *Error) {
	typ := strField(msg, "type")
	args, toast, sourceID, buildErr := buildActionCLIArgs(root, typ, msg)
	if buildErr != nil {
		return nil, fail("%v", buildErr)
	}
	if len(args) > 0 {
		if cerr := execCLIInProcess(root, args); cerr != nil {
			return nil, cerr
		}
	}
	out := map[string]interface{}{"ok": true, "type": typ}
	if toast != "" {
		out["toast"] = toast
	}
	if sourceID != "" {
		out["source_id"] = sourceID
	}
	return out, nil
}

// BuildStatusSnapshot returns the full status JSON payload for a workspace.
func BuildStatusSnapshot(root string) (map[string]interface{}, *Error) {
	a := ParseArgs([]string{"--root", root, "--actor", "agent"})
	ctx, e := NewCtx(a)
	if e != nil {
		return nil, e
	}
	_, data, serr := buildStatusOpts(ctx, nil, false)
	if serr != nil {
		return nil, serr
	}
	return data, nil
}

// runUIAction is the canonical action-to-CLI bridge invoked by the board and
// the built-in Web UI.
func runUIAction(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	var raw []byte
	var rerr error
	if data := strings.TrimSpace(a.Str("json-data")); data != "" {
		raw = []byte(data)
	} else {
		raw, rerr = io.ReadAll(os.Stdin)
		if rerr != nil {
			return fail("read ui-action JSON: %v", rerr)
		}
	}
	var msg map[string]interface{}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return fail("invalid ui-action JSON: %v", err)
	}
	out, aerr := RunUIActionMessage(ctx.Root, msg)
	if aerr != nil {
		return aerr
	}
	toast, _ := out["toast"].(string)
	ctx.Emit(toast+"\n", out)
	return nil
}
