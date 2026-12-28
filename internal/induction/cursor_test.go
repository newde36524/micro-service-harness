package induction

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestCursorDecision(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"true", "unconditional"}, {"storedDigest != queryDigest", "inverted"}, {"queryDigest==storedDigest", "equal"},
		{"storedDigest!=\"\" && storedDigest==queryDigest", "equal"}, {"false", ""}, {"storedDigest==storedDigest", ""}, {"storedDigest==queryDigest||true", ""}, {"helper(storedDigest,queryDigest)", ""},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package x;func ValidCursor(storedDigest,queryDigest string)bool{return "+tc.body+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := cursorDecision(f); got != tc.want {
			t.Errorf("%s got %q", tc.body, got)
		}
	}
}
