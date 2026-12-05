// Package devdocs embeds the developer docs that the binary serves.
package devdocs

import _ "embed"

// OpenAPI is docs/dev/openapi.yaml, the contract of /api/v1.
//
//go:embed openapi.yaml
var OpenAPI []byte
