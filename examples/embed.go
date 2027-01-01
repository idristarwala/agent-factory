package examples

import "embed"

// FS holds the starter domain folders so a release binary can run quickstart
// from any working directory.
//
//go:embed product-grouping health-wellness-claims support-requests price-records exception-sensing addons/price-checks
var FS embed.FS
