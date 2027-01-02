package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
)

func TestDomainResponsesHideTriggerSecret(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, owner := startAPIOn(t, item.dsn)
			id := fmt.Sprintf("hooked-%d", time.Now().UnixNano())
			const secret = "api-declared-hmac"
			definition := fmt.Sprintf(`{"domain":{"id":%q,"goal":"Decide whether a parcel record is complete",
				"case_definition":"parcel","skill":"Check the parcel.","allowed_answers":["complete","cannot_answer"],
				"risk":"low","spending_limit":50,"h_max":10,"expert_time_limit":5,"authorities":{"owner":["decide","act","policy"]},
				"triggers":[{"id":"hook-%s","kind":"webhook","secret":%q,"item_id":"parcel-a"}]},"skill":"Check the parcel."}`, id, id, secret)
			send := func(method, path, body string, headers map[string]string) (int, string) {
				t.Helper()
				req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader([]byte(body)))
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range headers {
					req.Header.Set(k, v)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				return resp.StatusCode, string(raw)
			}
			bearer := map[string]string{"Authorization": "Bearer " + owner}
			code, body := send(http.MethodPost, "/api/domains/load", definition, bearer)
			if code != http.StatusOK || strings.Contains(body, secret) {
				t.Fatalf("load -> %d %s", code, body)
			}
			for _, path := range []string{"/api/domains", "/api/domains/" + id, "/api/status"} {
				code, body := send(http.MethodGet, path, "", bearer)
				if code != http.StatusOK || !strings.Contains(body, id) {
					t.Fatalf("%s -> %d %s", path, code, body)
				}
				if strings.Contains(body, secret) {
					t.Fatalf("%s shows the trigger secret", path)
				}
			}
			ts := fmt.Sprint(f.Clock.Now().Unix())
			payload := `{"n":1}`
			code, body = send(http.MethodPost, "/api/domains/"+id+"/triggers/webhook/hook-"+id, payload, map[string]string{
				auth.SignatureHeader: auth.SignWebhook(secret, ts, []byte(payload)), auth.TimestampHeader: ts,
			})
			if code >= 300 {
				t.Fatalf("webhook -> %d %s", code, body)
			}
		})
	}
}
