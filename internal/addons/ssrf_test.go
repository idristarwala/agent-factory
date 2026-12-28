package addons_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/addons"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestValidateRefusesPrivateHTTPSToolURL(t *testing.T) {
	_, err := addons.Validate(model.AddonPackage{
		Name: "bad-tools", Version: "1.0.0",
		Tools: []model.AddonTool{{Name: "lookup", Kind: "http", URL: "https://127.0.0.1/lookup", ReadOnly: true}},
	})
	if err == nil {
		t.Fatal("private https tool url must be refused")
	}
	_, err = addons.Validate(model.AddonPackage{
		Name: "plain-tools", Version: "1.0.0",
		Tools: []model.AddonTool{{Name: "lookup", Kind: "http", URL: "http://tools.example/lookup", ReadOnly: true}},
	})
	if err == nil {
		t.Fatal("http tool url must be refused")
	}
}
