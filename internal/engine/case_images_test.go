package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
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
	}
	for _, ev := range cases[0].Evidence {
		if strings.Contains(strings.ToLower(ev.Name+strings.Join([]string{toText(ev.Value)}, "")), "base64") {
			t.Fatalf("image bytes reach the agents as text: %v", ev)
		}
	}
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
	if raw := strings.Join(m.teamRaws[before:], ""); !strings.Contains(raw, "could not be opened") {
		t.Fatal("the agents were not told about the missing image")
	}
}
