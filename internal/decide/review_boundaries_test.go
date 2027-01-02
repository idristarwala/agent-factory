package decide_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestPinIsCheckedAgainstTheConfirmedFields(t *testing.T) {
	correct := func(field string, value any) []model.FieldDecision {
		var out []model.FieldDecision
		for _, name := range []string{"sale_price", "list_price", "category", "sku"} {
			dec := model.FieldDecision{Field: name, Verdict: "accepted"}
			if name == field {
				dec.Verdict, dec.CorrectedValue = "corrected", value
			}
			out = append(out, dec)
		}
		return out
	}
	for name, tc := range map[string]struct {
		pinned any
		edits  []model.FieldDecision
		ok     bool
	}{
		"edit overwrites the pin":       {10.0, correct("sale_price", 12.0), false},
		"edit matches the pin":          {12.0, correct("sale_price", 12.0), true},
		"other edit keeps the conflict": {12.0, correct("list_price", 30.0), false},
		"no edit and no conflict":       {10.0, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := openFactory(t)
			d := definePriceDomain(t, f, nil, 10.0, 20.0)
			c, prop := openPricedCase(t, f, d.ID, "sku-1")
			if _, err := f.PinValue(d.ID, c.Members[0], "sale_price", owner().ID, "agreed price", tc.pinned); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Check(prop.ID, nil); err != nil {
				t.Fatal(err)
			}
			_, err := f.DecideFields(prop.ID, owner().ID, "accept", "", "", tc.edits)
			if (err == nil) != tc.ok || err != nil && !strings.Contains(err.Error(), "pinned") {
				t.Fatalf("err = %v, want allowed=%v", err, tc.ok)
			}
		})
	}
}

func reviewDSN(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		return dsn
	}
	return filepath.Join(t.TempDir(), "review.db")
}

// openReviewFactory uses PostgreSQL when DATABASE_URL is set.
func openReviewFactory(t *testing.T) *engine.Factory {
	t.Helper()
	f, err := engine.Open(reviewDSN(t), offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestDecidingKeepsAnotherTenantsClaim(t *testing.T) {
	f := openReviewFactory(t)
	d := define(t, f)
	c, prop := wave8Admit(t, f, d.ID, "parcel-claim-"+t.Name())
	other := f.WithTenant(store.WithTenant(nil, "tenant-other")).Store
	until := "2999-01-01T00:00:00Z"
	for _, st := range []*store.Store{f.Store, other} {
		if err := st.PutReviewClaim(store.ReviewClaim{CaseID: c.ID, ClaimedBy: owner().ID, ClaimedAt: "2026-01-01T00:00:00Z", ClaimedUntil: until}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	if claim, err := f.Store.GetReviewClaim(c.ID); err != nil || claim != nil {
		t.Fatalf("own claim = %#v, %v", claim, err)
	}
	if claim, err := other.GetReviewClaim(c.ID); err != nil || claim == nil {
		t.Fatalf("the other tenant lost its claim: %v", err)
	}
}

func TestReleasingAClaimNeedsAPerson(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	c, _ := wave8Admit(t, f, d.ID, "parcel-release")
	if err := f.Store.PutReviewClaim(store.ReviewClaim{CaseID: c.ID, ClaimedBy: owner().ID, ClaimedAt: "2026-01-01T00:00:00Z", ClaimedUntil: "2999-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", "  "} {
		if err := f.ReleaseClaim(c.ID, actor); err == nil {
			t.Fatalf("actor %q released the claim", actor)
		}
	}
	if claim, _ := f.Store.GetReviewClaim(c.ID); claim == nil {
		t.Fatal("the claim is gone")
	}
	if err := f.ReleaseClaim(c.ID, owner().ID); err != nil {
		t.Fatal(err)
	}
}
