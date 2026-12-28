package domaintest

import (
	"path/filepath"
	"testing"
)

func TestProductGroupingDomain(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "product-grouping")
	report, err := Run(dir, Options{MinExactMatch: 0.5, MinCheckPass: 0.5})
	if err != nil {
		t.Fatalf("%v %#v", err, report)
	}
	if !report.OK || report.DomainID != "product-grouping" {
		t.Fatalf("%#v", report)
	}
}
