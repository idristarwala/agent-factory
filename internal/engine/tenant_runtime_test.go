package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestTenantCopiesUseTheirOwnStore(t *testing.T) {
	f := openTrustFactory(t)
	_, _ = f.ListBoard("warm")
	a := f.WithTenant(store.WithTenant(context.Background(), "tenant-a"))
	b := f.WithTenant(store.WithTenant(context.Background(), "tenant-b"))
	if err := a.Store.Put("case", "ca", model.Case{ID: "ca", DomainID: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CaseView("ca"); err != nil {
		t.Fatalf("tenant a cannot open its own case: %v", err)
	}
	rec := a.archiveObservation(model.Case{ID: "ca"}, "crm", "secret of tenant a")
	got, err := b.recallObservation(model.Case{ID: "ca"}, rec.ID, 0, 100)
	if err == nil {
		t.Fatalf("tenant b read tenant a's tool result: %v", got)
	}
}

func TestTenantCopiesShareTheTokenSink(t *testing.T) {
	f := openTrustFactory(t)
	a := f.WithTenant(store.WithTenant(context.Background(), "tenant-a"))
	b := f.WithTenant(store.WithTenant(context.Background(), "tenant-b"))
	var got strings.Builder
	a.SetTokenSink("case-stream", func(delta string) { got.WriteString(delta) })
	b.publishToken("case-stream", "hello from the other copy")
	b.flushTokenRedactor("case-stream")
	if !strings.Contains(got.String(), "hello from the other copy") {
		t.Fatalf("sink set on one copy missed a publish from another: %q", got.String())
	}
}
