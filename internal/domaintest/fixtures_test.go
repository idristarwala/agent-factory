package domaintest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domaintest"
)

func TestInTreeBenchmarkFixtures(t *testing.T) {
	root := filepath.Join("..", "..", "benchmarks", "fixtures")
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"product-grouping", "support-requests", "health-wellness-claims", "price-records"} {
		dir := filepath.Join(root, name)
		report, err := domaintest.Run(dir, domaintest.Options{MinExactMatch: 0.8, MinCheckPass: 0.8})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !report.OK {
			t.Fatalf("%s report %#v", name, report)
		}
	}
}
