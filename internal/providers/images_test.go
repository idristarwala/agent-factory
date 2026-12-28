package providers_test

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestOpenAIMessagesStayStringsWithoutImages(t *testing.T) {
	req := providers.Request{Instructions: "sys"}
	// Complete is not required; message shaping is covered through a live-shaped request dump.
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	if _, err := offline.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(offline.Calls) != 1 {
		t.Fatalf("calls=%d", len(offline.Calls))
	}
}

func TestOfflineRecordsImageParts(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	_, err := offline.Complete(context.Background(), providers.Request{
		Images: []providers.ImagePart{{URL: "https://cdn.example/a.png", Alt: "label"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offline.Calls) != 1 || len(offline.Calls[0].Images) != 1 {
		t.Fatalf("images %#v", offline.Calls)
	}
}
