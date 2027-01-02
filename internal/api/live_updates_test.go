package api_test

import (
	"context"
	"io"
	"net/http"
	"testing"
)

func TestSSEKeepsAMultilinePayloadInOneEvent(t *testing.T) {
	f, srv, token := startAPI(t, "sse-lines.db")
	body := []byte("first\r\n\r\nevent: control\rid: 99\n\ndata: last")
	if _, _, err := f.StreamsBackend().Create(context.Background(), "cases/plain-text", "text/plain", true, body); err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/api/v1/streams/cases/plain-text"
	live := streamReq(t, token, http.MethodGet, url+"?offset=-1&live=sse", nil, nil)
	defer live.Body.Close()
	raw, err := io.ReadAll(live.Body)
	if err != nil {
		t.Fatal(err)
	}
	const offset = "00000000000000000001"
	want := "id: " + offset + "\nevent: data\ndata: first\ndata: \ndata: event: control\ndata: id: 99\ndata: \ndata: data: last\n\n" +
		"id: " + offset + "\nevent: control\n"
	if got := string(raw); len(got) < len(want) || got[:len(want)] != want {
		t.Fatalf("frames:\n%s\nwant prefix:\n%s", got, want)
	}
}

func TestTriggerEnabledFollowsTheBody(t *testing.T) {
	_, srv, token := startAPI(t, "trigger-enabled.db")
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": writeDomain(t), "people": []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}}},
	})
	base := srv.URL + "/api/domains/" + loaded["domain"].(map[string]any)["id"].(string) + "/triggers"
	for _, tc := range []struct {
		name, query string
		enabled     any
		want        bool
	}{
		{"absent", "", nil, true},
		{"absent with enabled=0", "?enabled=0", nil, false},
		{"true", "", true, true},
		{"false", "", false, false},
		{"true again", "", true, true},
		{"false with enabled=1", "?enabled=1", false, false},
	} {
		body := map[string]any{"id": "hook-toggle", "kind": "webhook", "secret": "s", "item_id": "x"}
		if tc.enabled != nil {
			body["enabled"] = tc.enabled
		}
		if got := post(t, token, base+tc.query, body); got["enabled"] != tc.want {
			t.Errorf("%s: response says enabled=%v, want %v", tc.name, got["enabled"], tc.want)
		}
		stored := get(t, token, base).([]any)
		if len(stored) != 1 || stored[0].(map[string]any)["enabled"] != tc.want {
			t.Errorf("%s: stored %v, want enabled=%v", tc.name, stored, tc.want)
		}
	}
}
