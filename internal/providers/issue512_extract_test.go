package providers

import "testing"

func TestOpenAIArrayContentIsExtracted(t *testing.T) {
	text, _, calls, _, err := extractChat("openai-compatible", []byte(`{
		"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"Hello Ada"}]},"finish_reason":"stop"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello Ada" || len(calls) != 0 {
		t.Fatalf("array content text=%q calls=%d", text, len(calls))
	}
}

func TestGeminiThoughtPartsAreNotReplyText(t *testing.T) {
	text, _, calls, _, err := extractChat("gemini", []byte(`{
		"candidates":[{"content":{"parts":[{"thought":true,"text":"respond"},{"text":"I can help with that return."}]},"finishReason":"STOP"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if text != "I can help with that return." || len(calls) != 0 {
		t.Fatalf("gemini text=%q calls=%d", text, len(calls))
	}
}
