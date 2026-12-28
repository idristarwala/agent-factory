package images_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func TestValidateAcceptsHTTPSAndPNGDataURL(t *testing.T) {
	httpsImg, err := images.Validate(model.ImageEvidence{URL: "https://cdn.example/photo.png", Alt: "label", Caption: "front"})
	if err != nil {
		t.Fatal(err)
	}
	if httpsImg.Source != "cdn.example" {
		t.Fatalf("source=%s", httpsImg.Source)
	}
	dataImg, err := images.Validate(model.ImageEvidence{URL: tinyPNG, Name: "pixel"})
	if err != nil {
		t.Fatal(err)
	}
	if dataImg.MIME != "image/png" || dataImg.ByteSize == 0 {
		t.Fatalf("data image %#v", dataImg)
	}
}

func TestValidateRefusesUnsafeURLsAndSVG(t *testing.T) {
	cases := []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://cdn.example/photo.png",
		"https://127.0.0.1/secret.png",
		"https://localhost/secret.png",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.8/img.png",
		"https://user:pass@cdn.example/photo.png",
		"data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+",
		"data:image/png;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==",
		"data:text/html;base64,PGh0bWw+",
	}
	for _, raw := range cases {
		if _, err := images.Validate(model.ImageEvidence{URL: raw}); err == nil {
			t.Fatalf("expected refusal for %s", raw)
		}
	}
}

func TestNormalizeCapsCountAndAssignsIDs(t *testing.T) {
	got, err := images.Normalize("case-1", []model.ImageEvidence{{URL: tinyPNG, Alt: "dot"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID == "" || got[0].CaseID != "case-1" {
		t.Fatalf("%#v", got)
	}
	tooMany := make([]model.ImageEvidence, images.MaxImages+1)
	for i := range tooMany {
		tooMany[i] = model.ImageEvidence{URL: "https://cdn.example/a.png"}
	}
	if _, err := images.Normalize("case-1", tooMany); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("expected count refusal, got %v", err)
	}
}
