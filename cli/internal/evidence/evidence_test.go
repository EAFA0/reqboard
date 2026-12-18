package evidence

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseOrdinaryEvidenceIsNotAConclusion(t *testing.T) {
	items := []string{
		"trace_id:abc123",
		"logid:9f8e7d",
		"test:TestCreateIssue",
		"free-form note about the run",
		"[note] ran the suite, all good",
		`{"level":"info","msg":"all good"}`,
		`{"test_cases":["TestCreateIssue"]}`,
		`{"remaining_gaps":[]}`,
		`{"non_pass":false}`,
		// Raw reports with verdicts nested under a wrapper are ordinary data.
		`{"results":[{"verdict":"FAIL"}]}`,
		`[{"verdict":"PASS"}]`,
	}
	for _, item := range items {
		c, ok, err := Parse(item, "")
		if err != nil {
			t.Fatalf("Parse(%q) error: %v", item, err)
		}
		if ok || c != nil {
			t.Fatalf("Parse(%q) should be ordinary evidence, got ok=%v c=%+v", item, ok, c)
		}
	}
}

func TestParseVerdictClassification(t *testing.T) {
	cases := []struct {
		raw         string
		wantVerdict bool
		wantPass    bool
	}{
		{`{"verdict":"PASS"}`, true, true},
		{`{"verdict":"pass"}`, true, true},
		{`{"verdict":"PASSED"}`, true, false},
		{`{"verdict":"OK"}`, true, false},
		{`{"verdict":"PASS_SCOPED"}`, true, false},
		{`{"verdict":"FAIL"}`, true, false},
		{`{"verdict":"NON_PASS"}`, true, false},
		{`{"verdict":"BYPASS"}`, true, false},
		{`{"verdict":null}`, true, false},
		{`{"verdict":""}`, true, false},
		{`{"non_pass":true}`, true, false},
	}
	for _, tc := range cases {
		c, ok, err := Parse(tc.raw, "")
		if err != nil || !ok || c == nil {
			t.Fatalf("Parse(%s): ok=%v err=%v c=%+v", tc.raw, ok, err, c)
		}
		if c.HasVerdict != tc.wantVerdict || c.Passed != tc.wantPass {
			t.Fatalf("Parse(%s): HasVerdict=%v Passed=%v, want %v/%v (verdict=%q)",
				tc.raw, c.HasVerdict, c.Passed, tc.wantVerdict, tc.wantPass, c.Verdict)
		}
	}
}

func TestParseRejectsAmbiguousNestedConclusions(t *testing.T) {
	// A top-level conclusion that also embeds a conclusion is ambiguous and must
	// be rejected so an inner FAIL can never be masked by an outer PASS.
	bad := []string{
		`{"verdict":"PASS","conclusion":{"verdict":"FAIL"}}`,
		`{"verdict":"PASS","details":{"verdict":"FAIL"}}`,
		`{"verdict":"PASS","items":[{"verdict":"FAIL"}]}`,
		`{"verdict":"PASS","results":[{"remaining_gaps":["left"]}]}`,
	}
	for _, raw := range bad {
		c, ok, err := Parse(raw, "")
		if !ok || err == nil || c != nil {
			t.Fatalf("Parse(%s) must be explicitly rejected, got ok=%v err=%v c=%+v", raw, ok, err, c)
		}
	}
	// A nested object without conclusion fields stays ordinary.
	if _, ok, err := Parse(`{"verdict":"PASS","meta":{"level":"info"}}`, ""); err != nil || !ok {
		t.Fatalf("ordinary nested metadata should still parse: ok=%v err=%v", ok, err)
	}
	// Wrapper objects and arrays that carry no top-level conclusion are raw data,
	// not ambiguous conclusions, so they stay ordinary.
	for _, raw := range []string{
		`{"results":[{"verdict":"FAIL"}]}`,
		`{"cases":[{"verdict":"PASS"},{"verdict":"FAIL"}]}`,
		`[{"verdict":"PASS"}]`,
	} {
		if c, ok, err := Parse(raw, ""); err != nil || ok || c != nil {
			t.Fatalf("raw report %s must stay ordinary, got ok=%v err=%v c=%+v", raw, ok, err, c)
		}
	}
}

func TestParseResiduals(t *testing.T) {
	c, ok, err := Parse(`{"verdict":"PASS_SCOPED","remaining_gaps":["scenario B not executed"]}`, "")
	if err != nil || !ok || c == nil {
		t.Fatalf("unexpected parse result: ok=%v err=%v c=%+v", ok, err, c)
	}
	if len(c.Residuals) != 1 || c.Residuals[0] != "scenario B not executed" {
		t.Fatalf("residuals = %+v", c.Residuals)
	}
	// A non-empty residual list without an explicit verdict is still a conclusion
	// that cannot pass.
	c, ok, err = Parse(`{"remaining_gaps":["leftover"]}`, "")
	if err != nil || !ok || c == nil || c.HasVerdict || c.Passed || len(c.Residuals) != 1 {
		t.Fatalf("gap-only conclusion parsed wrong: ok=%v err=%v c=%+v", ok, err, c)
	}
	// Empty residual list alone is not a conclusion.
	if _, ok, _ := Parse(`{"remaining_gaps":[]}`, ""); ok {
		t.Fatal("empty remaining_gaps must not be a structured conclusion")
	}
}

func TestParseCodeAssociation(t *testing.T) {
	c, ok, err := Parse(`{"verdict":"PASS","repo":"api","commit":"0123456789abcdef0123456789abcdef01234567","code_fingerprint":"abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"}`, "")
	if err != nil || !ok || c == nil {
		t.Fatalf("unexpected parse result: ok=%v err=%v", ok, err)
	}
	if len(c.CodeRefs) != 1 || c.CodeRefs[0] != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("code refs = %+v", c.CodeRefs)
	}
	if c.Fingerprint != "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789" {
		t.Fatalf("fingerprint = %q", c.Fingerprint)
	}
	if c.Repo != "api" {
		t.Fatalf("repo = %q", c.Repo)
	}
}

func TestParseJSONFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.json"), []byte(`{"verdict":"PASS_SCOPED"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, ok, err := Parse("report.json", root)
	if err != nil || !ok || c == nil || c.HasVerdict != true || c.Passed != false {
		t.Fatalf("file conclusion parsed wrong: ok=%v err=%v c=%+v", ok, err, c)
	}

	if _, ok, err := Parse("missing.json", root); err == nil || !ok {
		t.Fatalf("missing json file must be an unreadable conclusion, got ok=%v err=%v", ok, err)
	}
}

// TestRelativePathResolvesAgainstRootOnly guards against verifying a same-named
// file from the process working directory instead of the requirement root.
func TestRelativePathResolvesAgainstRootOnly(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.json"), []byte(`{"verdict":"PASS_SCOPED"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "report.json"), []byte(`{"verdict":"PASS"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(old) }()

	c, ok, err := Parse("report.json", root)
	if err != nil || !ok || c == nil {
		t.Fatalf("unexpected parse result: ok=%v err=%v", ok, err)
	}
	if c.Passed || c.Verdict != "PASS_SCOPED" {
		t.Fatalf("must read the requirement-root file, got Passed=%v Verdict=%q", c.Passed, c.Verdict)
	}
}

func TestParseMalformedInlineJSONFallsBackToOrdinary(t *testing.T) {
	// Inline text that merely starts like JSON is free-form evidence; only an
	// explicit .json path is a hard conclusion-read failure.
	for _, raw := range []string{`{"verdict":}`, `[note] ran the suite`, `[incomplete`} {
		c, ok, err := Parse(raw, "")
		if err != nil || ok || c != nil {
			t.Fatalf("Parse(%q) must fall back to ordinary evidence, got ok=%v err=%v c=%+v", raw, ok, err, c)
		}
	}
}
