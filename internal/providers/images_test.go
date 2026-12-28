package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestOpenAIMessagesStayStringsWithoutImages(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"answer\":\"complete\",\"reasons\":[\"ok\"],\"doubt\":0.1,\"cited_evidence\":[]}"}}]}`))
	}))
	defer srv.Close()
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Instructions: "sys",
		Messages:     []providers.Message{{Role: "user", Content: "plain text"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	messages, _ := payload["messages"].([]any)
	if len(messages) == 0 {
		t.Fatalf("messages=%#v", payload["messages"])
	}
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		if _, isString := msg["content"].(string); !isString {
			t.Fatalf("content should stay a string without images: %#v", msg["content"])
		}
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
