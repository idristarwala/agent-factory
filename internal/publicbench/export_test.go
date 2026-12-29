package publicbench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportAndValidateTSBAD(t *testing.T) {
	rows := []Point{
		{SeriesID: "a", Timestamp: "1", Score: 0.2},
		{SeriesID: "a", Timestamp: "2", Score: 0.8},
	}
	dir := t.TempDir()
	if _, err := ExportTSBAD(dir, rows, true); err == nil {
		t.Fatal("synthetic official export must fail")
	}
	path, err := ExportTSBAD(dir, rows, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTSBAD([]Point{{SeriesID: "", Timestamp: "1", Score: 0.1}}); err == nil {
		t.Fatal("missing series")
	}
	if err := ValidateTSBAD([]Point{{SeriesID: "a", Timestamp: "1", Score: 0.1}, {SeriesID: "a", Timestamp: "1", Score: 0.2}}); err == nil {
		t.Fatal("duplicate IDs")
	}
	if err := ValidateTSBAD([]Point{{SeriesID: "a", Timestamp: "1", Score: 0.1}, {SeriesID: "a", Timestamp: "0", Score: 0.2}}); err == nil {
		t.Fatal("mismatched timestamps")
	}
}

func TestChallengeIntakeRejectsUnsafePacks(t *testing.T) {
	dir := t.TempDir()
	if _, err := IntakeChallenge(dir); err == nil {
		t.Fatal("invalid schema")
	}
	writePack(t, dir, false, false, false)
	if _, err := IntakeChallenge(dir); err == nil {
		t.Fatal("missing license")
	}
	writePack(t, dir, true, true, false)
	if _, err := IntakeChallenge(dir); err == nil {
		t.Fatal("secrets")
	}
	writePack(t, dir, true, false, true)
	if _, err := IntakeChallenge(dir); err == nil {
		t.Fatal("executable")
	}
	writePack(t, dir, true, false, false)
	got, err := IntakeChallenge(dir)
	if err != nil || got.Status != "accepted" {
		t.Fatalf("good pack %#v %v", got, err)
	}
}

func writePack(t *testing.T, dir string, license, secret, executable bool) {
	t.Helper()
	_ = os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte("id: challenge\nname: Challenge\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "schema.json"), []byte(`{"type":"object"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "policies.yaml"), []byte("rules: []\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# skill\n"), 0o644)
	_ = os.Remove(filepath.Join(dir, "LICENSE"))
	_ = os.Remove(filepath.Join(dir, "payload.py"))
	if license {
		_ = os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("MIT\n"), 0o644)
	}
	if secret {
		_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("api_key = 'abcd1234secret'\n"), 0o644)
	} else {
		_ = os.Remove(filepath.Join(dir, "notes.txt"))
	}
	if executable {
		_ = os.WriteFile(filepath.Join(dir, "payload.py"), []byte("print(1)\n"), 0o644)
	}
}

func TestIsolatedEnvStripsSecrets(t *testing.T) {
	got := IsolatedEnv([]string{"PATH=/bin", "OPENROUTER_API_KEY=secret", "HOME=/tmp"})
	for _, kv := range got {
		if kv == "OPENROUTER_API_KEY=secret" {
			t.Fatal("secret leaked into isolated env")
		}
	}
}
