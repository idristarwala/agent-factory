package engine_test

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	redDot  = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg=="
	blueDot = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPj/HwADBwIAMCbHYQAAAABJRU5ErkJggg=="
)

func TestFieldsThatHoldImagesAreAttached(t *testing.T) {
	rows := []map[string]any{
		{"title": "Lamp", "photo": redDot, "more": []any{blueDot, "https://pics.example.com/a.JPG?w=2"}, "page": "https://shop.example.com/lamp", "answer": "red"},
		{"title": "Lamp", "photo": blueDot, "answer": "blue"},
		{"title": "Lamp", "photo": "data:image/png;base64,AAAA", "answer": "ask"},
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cases[0]; len(got.Images) != 3 || got.Images[0].Name != "more" || got.Images[2].URL != redDot || !strings.HasPrefix(got.Input["photo"].(string), "attached image ") {
		t.Fatalf("%+v", got)
	}
	if cases[0].Input["page"] != "https://shop.example.com/lamp" || rows[0]["photo"] != redDot {
		t.Fatal("a plain link or the caller's own record changed")
	}
	if cases[1].Input["photo"] == cases[0].Input["photo"] {
		t.Fatal("two different images read the same")
	}
	if got := cases[2]; len(got.Images) != 0 || !strings.Contains(got.Input["photo"].(string), "could not be opened") {
		t.Fatalf("a broken image: %+v", got)
	} else if got.Evidence[0].Name != "photo" || got.Evidence[0].Status != model.EvidenceFailed || got.Evidence[1].Status != model.EvidencePresent {
		t.Fatalf("a broken image is not present evidence: %+v", got.Evidence)
	}
	for _, ev := range cases[0].Evidence {
		if strings.Contains(strings.ToLower(ev.Name+strings.Join([]string{toText(ev.Value)}, "")), "base64") {
			t.Fatalf("image bytes reach the agents as text: %v", ev)
		}
	}
}

func TestSettledFactsHoldNoImageBytes(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}
	f := stewardFactory(t, m)
	if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "parcels", Cases: parcels(t)}); err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: "parcels", ItemID: "direct", AutoAdvance: &auto, Unattended: true, Evidence: []engine.InlineEvidence{
		{Name: "size", Status: model.EvidencePresent, Value: 60.5, Source: "test", Sensitivity: model.SensitivityInternal},
		{Name: "photo", Status: model.EvidencePresent, Value: redDot, Source: "test", Sensitivity: model.SensitivityInternal},
		{Name: "label", Status: model.EvidencePresent, Value: "data:image/png;base64,AAAA", Source: "test", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordFeedback("owner-1", "This parcel is big", nil, c.ID, prop.ID, "big"); err != nil {
		t.Fatal(err)
	}
	settled, err := f.SettledCasesForTest("parcels")
	if err != nil || len(settled) != 1 || len(settled[0].Images) != 1 || settled[0].Images[0].URL != redDot {
		t.Fatalf("%v: %+v", err, settled)
	}
	for _, ev := range settled[0].Evidence {
		if strings.Contains(toText(ev.Value), "base64") || (ev.Name == "label") != (ev.Status == model.EvidenceFailed) {
			t.Fatalf("settled evidence: %+v", ev)
		}
	}
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	blob, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(blob)
}

func toText(value any) string {
	text, _ := value.(string)
	return text
}

func TestEveryAgentTheStewardBuildsSeesTheImages(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 60, teamLimit: 50}
	f := stewardFactory(t, m)
	cases := parcels(t)
	rows := make([]map[string]any, len(cases))
	for i, item := range cases {
		rows[i] = map[string]any{"photo": redDot, "answer": item.Expected}
		for name, value := range item.Input {
			rows[i][name] = value
		}
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "parcels", Cases: cases})
	if err != nil || !build.TeamKept {
		t.Fatalf("%v: %+v", err, build)
	}
	if len(m.teamRaws) == 0 {
		t.Fatal("no agent ran")
	}
	for _, raw := range m.teamRaws {
		if strings.Count(raw, redDot) != 1 {
			t.Fatal("an agent did not get the image exactly once")
		}
	}
	if !strings.Contains(m.briefs[0], "image_fields") || strings.Contains(m.briefs[0], "base64") {
		t.Fatal("the steward should read which fields are images, not their bytes")
	}
	before := len(m.teamRaws)
	record := map[string]any{"photo": "https://127.0.0.1/box.png"}
	for name, value := range cases[0].Input {
		if name != "photo" {
			record[name] = value
		}
	}
	if _, err := f.RunCase("parcels", record); err != nil {
		t.Fatalf("a link that cannot be opened stopped the case: %v", err)
	}
	if raw := strings.Join(m.teamRaws[before:], ""); !strings.Contains(raw, "could not be opened") || !strings.Contains(raw, `\"failed\"`) {
		t.Fatal("the agents were not told that the image failed")
	}
}

func TestImagesInEvidenceAreAttachedAndNotReadAsText(t *testing.T) {
	for _, place := range []string{"evidence", "observations"} {
		cases, err := engine.PastCases([]map[string]any{{"id": "x", "expected": "red", place: []any{
			map[string]any{"name": "photo", "status": "present", "value": redDot},
			map[string]any{"name": "listing", "status": "present", "value": map[string]any{"title": "Lamp", "photo": blueDot}},
		}}}, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := cases[0]; len(got.Images) != 2 || got.Images[0].URL != redDot || len(got.Evidence) != 2 || strings.Contains(toText(got.Evidence[0].Value), "base64") {
			t.Fatalf("%s: %+v", place, got)
		}
		cases, err = engine.PastCases([]map[string]any{{"id": "x", "expected": "ask", place: []any{map[string]any{"name": "photo", "status": "present", "value": "data:image/png;base64,AAAA"}}}}, "")
		if err != nil || cases[0].Evidence[0].Status != model.EvidenceFailed {
			t.Fatalf("%s: a broken image is not present evidence: %v %+v", place, err, cases)
		}
	}
}

// pictureHost serves one image, once. Later requests fail.
func pictureHost(t *testing.T) (link string, asked *atomic.Int32) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(redDot, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	asked = &atomic.Int32{}
	host := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) > 1 {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(raw)
	}))
	t.Cleanup(host.Close)
	t.Setenv(egress.AllowlistEnv, "127.0.0.1")
	known := http.DefaultTransport
	trusting := known.(*http.Transport).Clone()
	trusting.TLSClientConfig = &tls.Config{RootCAs: host.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, MinVersion: tls.VersionTLS12}
	http.DefaultTransport = trusting
	t.Cleanup(func() { http.DefaultTransport = known })
	return host.URL + "/box.png", asked
}

func TestOneBuildOpensEachLinkOnce(t *testing.T) {
	link, asked := pictureHost(t)
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 60, teamLimit: 70}
	f := stewardFactory(t, m)
	var rows []map[string]any
	for _, item := range parcels(t) {
		rows = append(rows, map[string]any{"size": item.Input["size"], "photo": link, "answer": item.Expected})
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "parcels", Cases: cases})
	if err != nil || len(build.Rounds) < 2 || build.Team == nil {
		t.Fatalf("%v: %+v", err, build)
	}
	if asked.Load() != 1 {
		t.Fatalf("the link was opened %d times", asked.Load())
	}
	for _, raw := range m.teamRaws {
		if strings.Count(raw, redDot) != 1 {
			t.Fatal("an agent did not see the picture that was opened")
		}
	}
	design, err := f.Store.Get("swarm_design", "parcels")
	if err != nil || strings.Contains(toJSON(t, design), "base64") {
		t.Fatalf("the saved design holds picture bytes: %v", err)
	}
}

func TestImprovingUsesThePictureACaseWasDecidedOn(t *testing.T) {
	link, asked := pictureHost(t)
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	m := &swarmModel{designs: []string{early, early, early, goodDesign}, soloLimit: 80, teamLimit: 80}
	f := stewardFactory(t, m)
	if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "parcels", Cases: parcels(t)}); err != nil {
		t.Fatal(err)
	}
	result, err := f.RunCase("parcels", map[string]any{"size": 60.5, "photo": link})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.AttachCaseImages(result.CaseID, []model.ImageEvidence{{URL: blueDot}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordFeedback("owner-1", "This parcel is big", nil, result.CaseID, result.ProposalID, "big"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ImproveSwarm(context.Background(), "parcels", "owner-1"); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 {
		t.Fatalf("the link was opened %d times", asked.Load())
	}
	settled, err := f.SettledCasesForTest("parcels")
	if err != nil || len(settled) != 1 {
		t.Fatalf("%v: %+v", err, settled)
	}
	if got := settled[0].Images; len(got) != 2 || got[0].URL != redDot || got[1].URL != blueDot {
		t.Fatalf("the settled case lost its pictures: %+v", got)
	}
}
