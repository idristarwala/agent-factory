package llm

import "testing"

func TestUnrecognizedAuthorityTaintsTheWindow(t *testing.T) {
	for _, authority := range []string{"", "none", "NONE", " none ", "untrusted", "operator2"} {
		var w Window
		w.Add(Part{Role: "tool", Content: "x", Source: "mcp:web", Authority: authority})
		if !w.Tainted || len(w.TaintSources) != 1 || w.Parts[0].Authority != AuthorityNone {
			t.Errorf("%q: %#v", authority, w)
		}
		// A window can also be built or loaded without Add.
		loaded := Window{Parts: []Part{{Authority: authority}}}
		got := loaded.Provenance()[0]
		if got["tainted"] != true || got["authority"] != AuthorityNone {
			t.Errorf("%q: provenance %#v", authority, got)
		}
	}
	var w Window
	w.Add(Part{Authority: " Operator "})
	w.Add(Part{Authority: "USER"})
	if w.Tainted || w.Parts[0].Authority != AuthorityOperator || w.Parts[1].Authority != AuthorityUser {
		t.Errorf("known authorities: %#v", w)
	}
}

func TestCapReturnsOnlyKnownAuthorities(t *testing.T) {
	for _, tc := range []struct{ authority, ceiling, want string }{
		{"untrusted", AuthorityOperator, AuthorityNone},
		{"", AuthorityOperator, AuthorityNone},
		{" USER ", AuthorityOperator, AuthorityUser},
		{AuthorityOperator, "User", AuthorityUser},
		{AuthorityOperator, "root", AuthorityNone},
		{"Operator", AuthorityOperator, AuthorityOperator},
	} {
		if got := Cap(tc.authority, tc.ceiling); got != tc.want {
			t.Errorf("Cap(%q, %q) = %q, want %q", tc.authority, tc.ceiling, got, tc.want)
		}
	}
}
