package decide

import (
	"path/filepath"
	"testing"
)

func TestArtifactDirIsScopedToTenantAndSubject(t *testing.T) {
	t.Setenv(ArtifactRootEnv, "/data")
	for _, tc := range []struct{ tenant, kind, id, want string }{
		{"", "case", "case_1", "/data/default/case/case_1"},
		{"acme", "case", "case_1", "/data/tenants/acme/case/case_1"},
		{"acme", "investigation", "inv_1", "/data/tenants/acme/investigation/inv_1"},
		{"default", "case", "case_1", "/data/tenants/default/case/case_1"},
		{"../acme", "case", "case_1", ""},
		{".", "case", "case_1", ""},
		{"acme", "case", "../../other/case/case_1", ""},
		{"acme", "case", "", ""},
	} {
		if got := ArtifactDir(tc.tenant, tc.kind, tc.id); got != filepath.FromSlash(tc.want) {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
	t.Setenv(ArtifactRootEnv, "")
	if got := ArtifactDir("", "case", "c"); got != filepath.Join(".agent-factory", "artifacts", "default", "case", "c") {
		t.Errorf("default root: %q", got)
	}
}
