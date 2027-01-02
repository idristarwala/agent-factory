package store_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestMigrationRemovesTriggerSecretsFromDomains(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("legacy-%d", time.Now().UnixNano())
		tenants := []string{"", "tenant-" + id}
		for _, tenant := range tenants {
			view := st.For(store.WithTenant(context.Background(), tenant))
			if err := view.Put("domain", id, map[string]any{
				"id": id, "goal": "keep", "spending_limit": 12.5,
				"triggers": []any{
					map[string]any{"id": "hook", "kind": "webhook", "secret": "plain-hmac"},
					map[string]any{"id": "tick", "kind": "schedule", "interval_seconds": 60},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.Rollback(28); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		for _, tenant := range tenants {
			body, err := st.For(store.WithTenant(context.Background(), tenant)).Get("domain", id)
			if err != nil || body == nil {
				t.Fatalf("%s tenant %q: %#v %v", dsn, tenant, body, err)
			}
			if strings.Contains(fmt.Sprint(body), "plain-hmac") {
				t.Fatalf("%s tenant %q still holds the secret: %#v", dsn, tenant, body)
			}
			hook := body["triggers"].([]any)[0].(map[string]any)
			tick := body["triggers"].([]any)[1].(map[string]any)
			if hook["has_secret"] != true || hook["id"] != "hook" || tick["has_secret"] != nil || body["spending_limit"] != 12.5 {
				t.Fatalf("%s tenant %q lost data: %#v", dsn, tenant, body)
			}
		}
		_ = st.Close()
	}
}
