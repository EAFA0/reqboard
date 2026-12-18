// Package evidence parses structured verification conclusions attached to
// acceptance/test nodes.
//
// A structured conclusion is a JSON object carrying at least one of these
// top-level fields:
//   - a `verdict` key (even when its value is null or empty),
//   - a truthy `non_pass` marker,
//   - a non-empty `remaining_gaps` list.
//
// Anything else (logs, test-case dumps, plain text such as "[note] ...") stays
// ordinary evidence. A valid JSON object/array whose top level carries no
// conclusion fields is raw report data even when nested items mention a
// verdict, so a normal test report can never be mistaken for a conclusion.
// Only the exact verdict PASS is accepted; every other value, including null,
// empty and PASS_SCOPED, is not a pass. A top-level conclusion that also embeds
// a nested conclusion is rejected as ambiguous instead of being flattened, so an
// inner FAIL can never be masked by an outer PASS.
package evidence

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Conclusion is the normalized view of one structured report object.
type Conclusion struct {
	HasVerdict  bool
	Passed      bool
	Verdict     string
	Residuals   []string
	CodeRefs    []string
	Fingerprint string
	Repo        string
}

var (
	hexRefRe  = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	hexHashRe = regexp.MustCompile(`^[0-9a-fA-F]{32,128}$`)

	noneValues = map[string]bool{
		"": true, "none": true, "nil": true, "null": true, "n/a": true, "na": true,
		"[]": true, "{}": true,
	}
)

// Parse returns (conclusion, true, nil) for JSON that carries top-level
// conclusion fields, (nil, false, nil) for ordinary text/JSON evidence, and an
// error only when an explicit .json conclusion cannot be read or a top-level
// conclusion embeds a nested one. An inline string that merely looks like JSON
// (for example "[note] ..." or a malformed blob) falls back to ordinary
// evidence; only an explicit .json path is treated as a conclusion attempt that
// must be readable.
func Parse(item, root string) (*Conclusion, bool, error) {
	raw := strings.TrimSpace(item)
	if raw == "" {
		return nil, false, nil
	}

	if startsJSON(raw) {
		v, err := decodeJSON([]byte(raw))
		if err != nil {
			// Not valid JSON: free-form evidence such as "[note] ..." or a
			// malformed dump. It cannot prove a verdict, so keep it ordinary.
			return nil, false, nil
		}
		return conclusionFromValue(v)
	}

	if path, ok := existingJSONPath(raw, root); ok {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, true, fmt.Errorf("read structured conclusion %s: %w", raw, err)
		}
		v, err := decodeJSON(data)
		if err != nil {
			return nil, true, fmt.Errorf("structured conclusion %s is not valid JSON: %w", raw, err)
		}
		return conclusionFromValue(v)
	}
	if strings.HasSuffix(strings.ToLower(raw), ".json") {
		return nil, true, fmt.Errorf("structured conclusion file not found: %s", raw)
	}
	return nil, false, nil
}

func startsJSON(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	return s[0] == '{' || s[0] == '['
}

func decodeJSON(data []byte) (interface{}, error) {
	var v interface{}
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// existingJSONPath resolves a .json conclusion path. Relative paths are resolved
// against the requirement root only; the process working directory is never
// consulted, so a same-named file in cwd cannot be verified by accident.
func existingJSONPath(payload, root string) (string, bool) {
	p := strings.TrimSpace(payload)
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".json") {
		return "", false
	}
	candidate := p
	if !filepath.IsAbs(p) {
		if root == "" {
			return "", false
		}
		candidate = filepath.Join(root, p)
	}
	st, err := os.Stat(candidate)
	if err == nil && !st.IsDir() {
		return candidate, true
	}
	return "", false
}

// conclusionFromValue returns (nil, false, nil) when the JSON carries no
// top-level conclusion fields. Raw reports (arrays, or objects whose verdict-like
// fields are nested under a wrapper) are ordinary evidence. A top-level
// conclusion that also embeds a nested conclusion is rejected as ambiguous.
func conclusionFromValue(v interface{}) (*Conclusion, bool, error) {
	m, ok := v.(map[string]interface{})
	if !ok {
		// A top-level array or scalar is a raw data dump, never a conclusion.
		return nil, false, nil
	}
	if !topLevelConclusionFields(m) {
		// No conclusion at the top level: raw report data, even if nested items
		// happen to contain verdict keys.
		return nil, false, nil
	}
	for k, val := range m {
		switch k {
		case "verdict", "non_pass", "remaining_gaps":
			continue
		}
		if containsConclusionFields(val) {
			return nil, true, fmt.Errorf("nested conclusion under %q is not supported; declare a single conclusion at the top level", k)
		}
	}
	return parseFlat(m), true, nil
}

// topLevelConclusionFields reports whether m itself declares a conclusion.
func topLevelConclusionFields(m map[string]interface{}) bool {
	if _, ok := m["verdict"]; ok {
		return true
	}
	if raw, ok := m["non_pass"]; ok {
		if b, isBool := raw.(bool); isBool {
			if b {
				return true
			}
		} else if len(residualFromValue(raw)) > 0 {
			return true
		}
	}
	if raw, ok := m["remaining_gaps"]; ok {
		if len(residualFromValue(raw)) > 0 {
			return true
		}
	}
	return false
}

// containsConclusionFields reports whether v (recursively) carries conclusion
// fields. Used only to reject nested/array conclusions.
func containsConclusionFields(v interface{}) bool {
	switch x := v.(type) {
	case map[string]interface{}:
		if _, ok := x["verdict"]; ok {
			return true
		}
		if raw, ok := x["non_pass"]; ok {
			if b, isBool := raw.(bool); isBool {
				if b {
					return true
				}
			} else if len(residualFromValue(raw)) > 0 {
				return true
			}
		}
		if raw, ok := x["remaining_gaps"]; ok {
			if len(residualFromValue(raw)) > 0 {
				return true
			}
		}
		for _, item := range x {
			if containsConclusionFields(item) {
				return true
			}
		}
	case []interface{}:
		for _, item := range x {
			if containsConclusionFields(item) {
				return true
			}
		}
	}
	return false
}

func parseFlat(m map[string]interface{}) *Conclusion {
	c := &Conclusion{}

	if raw, ok := m["verdict"]; ok {
		c.HasVerdict = true
		if s, isStr := raw.(string); isStr {
			c.Verdict = strings.TrimSpace(s)
		} else {
			c.Verdict = compactJSON(raw)
		}
		c.Passed = strings.EqualFold(c.Verdict, "PASS")
	}

	if raw, ok := m["non_pass"]; ok {
		if b, isBool := raw.(bool); isBool {
			if b {
				c.HasVerdict = true
				if c.Verdict == "" {
					c.Verdict = "non_pass"
				}
				c.Passed = false
			}
		} else if found := residualFromValue(raw); len(found) > 0 {
			c.Residuals = append(c.Residuals, found...)
			c.Passed = false
		}
	}

	if raw, ok := m["remaining_gaps"]; ok {
		if found := residualFromValue(raw); len(found) > 0 {
			c.Residuals = append(c.Residuals, found...)
			c.Passed = false
		}
	}

	if raw, ok := m["commit"]; ok {
		collectCodeRefs(raw, &c.CodeRefs)
	}
	if s, ok := stringValue(m["code_fingerprint"]); ok && hexHashRe.MatchString(s) {
		c.Fingerprint = s
	}
	if s, ok := stringValue(m["repo"]); ok {
		c.Repo = s
	}
	if !c.HasVerdict {
		c.Passed = false
	}
	c.Residuals = uniqueStrings(c.Residuals)
	c.CodeRefs = uniqueStrings(c.CodeRefs)
	return c
}

func stringValue(v interface{}) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = strings.TrimSpace(s)
	return s, s != ""
}

func residualFromValue(v interface{}) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		s := strings.TrimSpace(x)
		if noneValues[strings.ToLower(s)] {
			return nil
		}
		if startsJSON(s) {
			if inner, err := decodeJSON([]byte(s)); err == nil {
				return residualFromValue(inner)
			}
		}
		return []string{s}
	case []interface{}:
		var out []string
		for _, item := range x {
			out = append(out, residualFromValue(item)...)
		}
		return out
	case map[string]interface{}:
		if len(x) == 0 {
			return nil
		}
		if b, ok := x["resolved"].(bool); ok && b {
			return nil
		}
		return []string{compactJSON(x)}
	case bool:
		if x {
			return []string{"true"}
		}
		return nil
	case float64:
		if x > 0 {
			return []string{strconv.FormatFloat(x, 'f', -1, 64)}
		}
		return nil
	default:
		return nil
	}
}

func collectCodeRefs(v interface{}, out *[]string) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if hexRefRe.MatchString(s) {
			*out = append(*out, s)
		}
	case []interface{}:
		for _, item := range x {
			collectCodeRefs(item, out)
		}
	case map[string]interface{}:
		for _, item := range x {
			collectCodeRefs(item, out)
		}
	}
}

func compactJSON(v interface{}) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
