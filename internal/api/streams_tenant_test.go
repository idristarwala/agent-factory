package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestStreamRoutesStayInTenant(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, _ := startAPIOn(t, item.dsn)
			suffix := fmt.Sprint(time.Now().UnixNano())
			tokens := map[string]string{}
			for _, name := range []string{"a", "b"} {
				view := f.WithTenant(store.WithTenant(context.Background(), name+"-"+suffix))
				if err := view.RegisterPerson(model.Person{ID: "owner-" + name, Name: name, Authorities: []string{"owner"}}); err != nil {
					t.Fatal(err)
				}
				tok, err := view.IssueNamedToken("", "owner-"+name, "owner", []string{"*"}, "")
				if err != nil {
					t.Fatal(err)
				}
				tokens[name] = tok.Token
			}
			type reply struct {
				code   int
				body   string
				header http.Header
			}
			send := func(tenant, method, path, body string, headers ...string) reply {
				req, err := http.NewRequest(method, srv.URL+"/api/v1/streams/"+path, strings.NewReader(body))
				if err != nil {
					t.Error(err)
					return reply{}
				}
				req.Header.Set("Authorization", "Bearer "+tokens[tenant])
				req.Header.Set("Content-Type", "application/json")
				for i := 0; i+1 < len(headers); i += 2 {
					req.Header.Set(headers[i], headers[i+1])
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					return reply{}
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				return reply{resp.StatusCode, string(raw), resp.Header}
			}
			for _, path := range []string{"events", "domains/shared/events", "cases/shared"} {
				if got := send("a", http.MethodPut, path, ""); got.code >= 300 {
					t.Fatalf("%s create a -> %d %s", path, got.code, got.body)
				}
				if got := send("a", http.MethodPost, path, `{"from":"tenant-a"}`); got.code >= 300 {
					t.Fatalf("%s append a -> %d %s", path, got.code, got.body)
				}
				if got := send("b", http.MethodGet, path+"?offset=-1", ""); strings.Contains(got.body, "tenant-a") {
					t.Fatalf("%s tenant b read %s", path, got.body)
				}

				// Tenant a waits for news. Writes and a close by tenant b must
				// not wake it, and its own write must.
				tail := send("a", http.MethodHead, path, "").header.Get("Stream-Next-Offset")
				live := make(chan reply, 1)
				go func() { live <- send("a", http.MethodGet, path+"?live=long-poll&offset="+tail, "") }()
				if got := send("b", http.MethodPost, path, `{"from":"tenant-b"}`); got.code >= 300 {
					t.Fatalf("%s append b -> %d %s", path, got.code, got.body)
				}
				if got := send("b", http.MethodPost, path, "", "Stream-Closed", "true"); got.code >= 300 {
					t.Fatalf("%s close b -> %d %s", path, got.code, got.body)
				}
				select {
				case got := <-live:
					t.Fatalf("%s tenant a woke for tenant b: %d %s", path, got.code, got.body)
				case <-time.After(300 * time.Millisecond):
				}
				if got := send("a", http.MethodPost, path, `{"from":"tenant-a","n":2}`); got.code >= 300 {
					t.Fatalf("%s append after b closed its own -> %d %s", path, got.code, got.body)
				}
				select {
				case got := <-live:
					if !strings.Contains(got.body, `"n":2`) || strings.Contains(got.body, "tenant-b") {
						t.Fatalf("%s live read %d %s", path, got.code, got.body)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s tenant a missed its own write", path)
				}
			}
		})
	}
}
