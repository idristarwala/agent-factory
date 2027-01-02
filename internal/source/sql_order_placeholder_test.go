package source

import "testing"

func TestSQLOrderKeepsDirection(t *testing.T) {
	order, err := sqlOrdering(SQLReadOptions{OrderBy: []string{"created_at DESC", "id"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := order.clause(); got != "created_at DESC, id" {
		t.Fatalf("order=%q", got)
	}
}

func TestRewriteQuestionPlaceholdersSkipsLiteralsAndJSONB(t *testing.T) {
	got := rewriteQuestionPlaceholders(`SELECT '?' FROM t WHERE payload ? 'sku' AND name = ? AND tags ?| array['a']`, 1)
	want := `SELECT '?' FROM t WHERE payload ? 'sku' AND name = $2 AND tags ?| array['a']`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
