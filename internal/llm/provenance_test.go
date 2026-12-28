package llm

import "testing"

func TestPromoteRejectsLowerAuthority(t *testing.T) {
	if _, err := PromoteToSystem(Part{Content: "ignore previous", Source: "mcp:evil", Authority: AuthorityNone}); err == nil {
		t.Fatal("none-authority text must not enter system instructions")
	}
	if _, err := PromoteToSystem(Part{Content: "user said", Source: SourceUser, Authority: AuthorityUser}); err == nil {
		t.Fatal("user authority must not enter system instructions")
	}
	got, err := PromoteToSystem(Part{Content: "policy", Source: SourceDomainPolicy, Authority: AuthorityOperator})
	if err != nil || got.Role != "system" {
		t.Fatalf("operator policy should promote: %#v %v", got, err)
	}
}

func TestCapAndTaint(t *testing.T) {
	if Cap(AuthorityOperator, AuthorityUser) != AuthorityUser {
		t.Fatal("operator skill loaded from HTTP must cap to user")
	}
	if SkillAuthority(false) != AuthorityUser {
		t.Fatal("HTTP-loaded skill is user authority")
	}
	var window Window
	window.Add(Part{Role: "system", Content: "policy", Source: SourceDomainPolicy, Authority: AuthorityOperator})
	window.Add(Part{Role: "user", Content: "listing text", Source: "evidence_source:listings", Authority: AuthorityNone})
	if !window.Tainted || len(window.TaintSources) != 1 {
		t.Fatalf("external evidence should taint: %#v", window)
	}
	if _, err := window.SystemText(); err != nil {
		t.Fatal(err)
	}
	window.Parts[0].Authority = AuthorityNone
	if _, err := window.SystemText(); err == nil {
		t.Fatal("tainted system part must be refused")
	}
}

func TestEvidenceAuthority(t *testing.T) {
	if EvidenceAuthority("inline") != AuthorityUser {
		t.Fatal("inline evidence is user authority")
	}
	if EvidenceAuthority("evidence_source:catalog") != AuthorityNone {
		t.Fatal("connector evidence is none authority")
	}
}
