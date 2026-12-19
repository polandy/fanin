// Package devdocs embeds the files of docs/dev that the binary serves.
package devdocs

import _ "embed"

// OpenAPI is docs/dev/openapi.yaml, the API contract.
//
//go:embed openapi.yaml
var OpenAPI []byte
