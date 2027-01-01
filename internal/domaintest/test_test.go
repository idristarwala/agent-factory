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

func TestExceptionSensingDomain(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "exception-sensing")
	report, err := Run(dir, Options{RequireEval: true, MinExactMatch: 0.8, MinCheckPass: 0.8})
	if err != nil {
		t.Fatalf("%v %#v", err, report)
	}
	if !report.OK || report.DomainID != "exception-sensing" {
		t.Fatalf("%#v", report)
	}
}
