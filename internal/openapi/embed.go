package openapi

import _ "embed"

// Spec is the embedded OpenAPI 3.1 document served at /api/v1/openapi.json.
//
//go:embed openapi.json
var Spec []byte
