package gitx

import (
	"testing"
)

func TestAuthorMatcher(t *testing.T) {
	// Empty explicit + empty fallback => Empty() triggers safe fallback (show all).
	empty := NewAuthorMatcher(nil, AuthorInfo{})
	if !empty.Empty() {
		t.Fatal("expected empty matcher when neither explicit nor git config is set")
	}
	if empty.Matches(AuthorInfo{Name: "Alice", Email: "alice@example.com"}) {
		t.Fatal("empty matcher should not match")
	}

	// Default fallback uses repo user.email (case-insensitive).
	def := NewAuthorMatcher(nil, AuthorInfo{Name: "Dev", Email: "Me@Example.com"})
	if def.Empty() {
		t.Fatal("expected non-empty matcher from fallback email")
	}
	if !def.Matches(AuthorInfo{Name: "Other Name", Email: "me@example.com"}) {
		t.Fatal("expected email match ignoring case")
	}
	if def.Matches(AuthorInfo{Name: "Alice", Email: "alice@example.com"}) {
		t.Fatal("should not match different email")
	}

	// Explicit list supports both full emails and bare names/local-parts.
	exp := NewAuthorMatcher([]string{"work@example.com", "alice"}, AuthorInfo{Email: "ignored@example.com"})
	if !exp.Matches(AuthorInfo{Email: "WORK@example.com"}) {
		t.Fatal("expected explicit email match")
	}
	if !exp.Matches(AuthorInfo{Name: "Alice", Email: "other@example.org"}) {
		t.Fatal("expected explicit name match")
	}
	if !exp.Matches(AuthorInfo{Name: "Someone", Email: "alice@example.org"}) {
		t.Fatal("expected explicit email local-part match")
	}
	if exp.Matches(AuthorInfo{Email: "ignored@example.com"}) {
		t.Fatal("explicit list should supersede fallback")
	}
}
