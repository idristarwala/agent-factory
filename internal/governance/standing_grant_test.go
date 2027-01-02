package governance

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestStandingPermissionIsGrantedOnlyByWhoHoldsTheAction(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	h.domains["d1"] = model.Domain{ID: "d1", Authorities: map[string][]string{
		"owner": {"decide", "act", "policy"}, "reviewer": {"decide"}, "operator": {"act"}, "everything": {"*"},
	}}
	for id, role := range map[string]string{"owner-1": "owner", "policy-1": "policy", "reviewer-1": "reviewer", "operator-1": "operator", "everything-1": "everything"} {
		h.people[id] = model.Person{ID: id, Name: id, Authorities: []string{role}}
	}
	s := serviceWith(h)
	for _, tc := range []struct {
		person, action string
		ok             bool
	}{
		{"reviewer-1", "act", false}, {"reviewer-1", "*", false}, {"reviewer-1", "", false}, {"reviewer-1", "decide", true},
		{"operator-1", "act", true}, {"operator-1", "decide", false}, {"operator-1", "*", false},
		{"everything-1", "*", false}, {"owner-1", "*", true}, {"policy-1", "*", true},
	} {
		perm, err := s.GrantStanding(tc.person, "d1", "item", tc.action, 1, 3, 10, "", 0.2)
		if (err == nil) != tc.ok {
			t.Errorf("%s granting %q: err=%v, want allowed=%v", tc.person, tc.action, err, tc.ok)
		}
		if !tc.ok && perm.ID != "" {
			t.Errorf("%s granting %q still made a permission", tc.person, tc.action)
		}
	}
}
