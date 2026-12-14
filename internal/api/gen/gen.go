// Package gen is the Go client and the models generated from docs/dev/openapi.yaml; `make gen` rewrites it.
package gen

//go:generate go tool oapi-codegen -config oapi-codegen.yaml -o client.gen.go ../../../docs/dev/openapi.yaml
