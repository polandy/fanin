package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"gopkg.in/yaml.v3"
)

const (
	openAPIPath    = "../../docs/dev/openapi.yaml"
	apiPrefix      = "/api/v1/"
	schemaRefStart = "#/components/schemas/"
	responseRef    = "#/components/responses/"
	refKey         = "$ref"
	kindDateTime   = "date-time"
	kindString     = "string"
	kindInteger    = "integer"
)

type oaSchema struct {
	Ref                  string               `yaml:"$ref"`
	Type                 string               `yaml:"type"`
	Format               string               `yaml:"format"`
	Items                *oaSchema            `yaml:"items"`
	AdditionalProperties *oaSchema            `yaml:"additionalProperties"`
	Properties           map[string]*oaSchema `yaml:"properties"`
	Required             []string             `yaml:"required"`
}

type oaOperation struct {
	Security []map[string][]string `yaml:"security"`
}

type oaDoc struct {
	OpenAPI string                            `yaml:"openapi"`
	Paths   map[string]map[string]oaOperation `yaml:"paths"`
	Comp    struct {
		Schemas   map[string]*oaSchema `yaml:"schemas"`
		Responses map[string]any       `yaml:"responses"`
	} `yaml:"components"`
}

// canon is the comparable shape of a schema: a scalar kind, array<..>, map<..> or ref:Name.
func (s *oaSchema) canon() string {
	switch {
	case s == nil:
		return "?"
	case s.Ref != "":
		return "ref:" + strings.TrimPrefix(s.Ref, schemaRefStart)
	case s.Type == "array":
		return "array<" + s.Items.canon() + ">"
	case s.Type == "object" && s.AdditionalProperties != nil:
		return "map<" + s.AdditionalProperties.canon() + ">"
	case s.Format == kindDateTime:
		return kindDateTime
	}
	return s.Type
}

type wireField struct {
	name     string
	canon    string
	required bool
}

func loadOpenAPI(t *testing.T) (oaDoc, any) {
	t.Helper()
	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatalf("read the API contract: %v; it lives at docs/dev/openapi.yaml", err)
	}
	var doc oaDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", openAPIPath, err)
	}
	var generic any
	if err := yaml.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("parse %s: %v", openAPIPath, err)
	}
	return doc, generic
}

func goCanon(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		switch x.Name {
		case "string":
			return kindString
		case "bool":
			return "boolean"
		case "int", "int32", "int64":
			return kindInteger
		case "float64":
			return "number"
		}
		return "ref:" + x.Name
	case *ast.SelectorExpr:
		return kindDateTime // time.Time is the only package type in wire
	case *ast.StarExpr:
		return goCanon(x.X)
	case *ast.ArrayType:
		return "array<" + goCanon(x.Elt) + ">"
	case *ast.MapType:
		return "map<" + goCanon(x.Value) + ">"
	}
	return "?"
}

// wireTypes returns the exported struct types of internal/api/wire with their JSON fields.
func wireTypes(t *testing.T) map[string][]wireField {
	t.Helper()
	fset := token.NewFileSet()
	paths, err := filepath.Glob("wire/*.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("list internal/api/wire: %v (%d files)", err, len(paths))
	}
	out := map[string][]wireField{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, sp := range gd.Specs {
				ts := sp.(*ast.TypeSpec)
				if st, ok := ts.Type.(*ast.StructType); ok && ts.Name.IsExported() {
					out[ts.Name.Name] = structFields(t, st)
				}
			}
		}
	}
	return out
}

func structFields(t *testing.T, st *ast.StructType) []wireField {
	t.Helper()
	var fields []wireField
	for _, f := range st.Fields.List {
		if f.Tag == nil || len(f.Names) != 1 {
			t.Fatalf("wire field %v has no json tag or is embedded; tag it so the contract can follow", f.Names)
		}
		tag, err := strconv.Unquote(f.Tag.Value)
		if err != nil {
			t.Fatalf("wire tag %s: %v", f.Tag.Value, err)
		}
		parts := strings.Split(reflect.StructTag(tag).Get("json"), ",")
		if parts[0] == "-" {
			continue
		}
		fields = append(fields, wireField{
			name:     parts[0],
			canon:    goCanon(f.Type),
			required: !slices.Contains(parts[1:], "omitempty") && !slices.Contains(parts[1:], "omitzero"),
		})
	}
	return fields
}

func collectRefs(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && k == refKey {
				*out = append(*out, s)
				continue
			}
			collectRefs(val, out)
		}
	case []any:
		for _, val := range x {
			collectRefs(val, out)
		}
	}
}

// see SCENARIOS AC-1: every /api/v1 route is in the OpenAPI file and nothing else is.
func TestOpenAPIDocumentsEveryRoute(t *testing.T) {
	doc, _ := loadOpenAPI(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	want := map[string]Auth{}
	for _, rt := range reg.Routes() {
		method, path, _ := strings.Cut(rt.Pattern, " ")
		if strings.HasPrefix(path, apiPrefix) {
			want[method+" "+path] = rt.Auth
		}
	}
	got := map[string]oaOperation{}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			got[strings.ToUpper(method)+" "+path] = op
		}
	}
	var wantKeys, gotKeys []string
	for k := range want {
		wantKeys = append(wantKeys, k)
	}
	for k := range got {
		gotKeys = append(gotKeys, k)
	}
	slices.Sort(wantKeys)
	slices.Sort(gotKeys)
	if d := cmp.Diff(wantKeys, gotKeys); d != "" {
		t.Errorf("routes of the server (-) against %s (+); document the route or drop it from the file:\n%s", openAPIPath, d)
	}
}

// see SCENARIOS AC-1: a command route names the security scheme of its Auth.
func TestOpenAPISecurityMatchesAuth(t *testing.T) {
	doc, _ := loadOpenAPI(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	scheme := map[Auth][]string{AuthOwner: {"ownerToken"}, AuthQueue: {"ownerToken", "queueToken"}, AuthRun: {"runToken"}, AuthConfirm: {"confirmToken"}}
	for _, rt := range reg.Routes() {
		method, path, _ := strings.Cut(rt.Pattern, " ")
		if !strings.HasPrefix(path, apiPrefix) || method == "GET" {
			continue
		}
		op := doc.Paths[path][strings.ToLower(method)]
		var got []string
		for _, req := range op.Security {
			for name := range req {
				got = append(got, name)
			}
		}
		want := scheme[rt.Auth]
		slices.Sort(got)
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("%s: security schemes (-want +got); set security to the scheme of its Auth:\n%s", rt.Pattern, d)
		}
	}
}

// see SCENARIOS AC-1: every wire type is a schema with the same fields, kinds and required set, and no schema is extra.
func TestOpenAPISchemasMatchWire(t *testing.T) {
	doc, generic := loadOpenAPI(t)
	types := wireTypes(t)
	var wantNames, gotNames []string
	for n := range types {
		wantNames = append(wantNames, n)
	}
	for n := range doc.Comp.Schemas {
		gotNames = append(gotNames, n)
	}
	slices.Sort(wantNames)
	slices.Sort(gotNames)
	if d := cmp.Diff(wantNames, gotNames); d != "" {
		t.Errorf("types of internal/api/wire (-) against components.schemas (+); add or drop the schema:\n%s", d)
	}
	for name, fields := range types {
		schema := doc.Comp.Schemas[name]
		if schema == nil {
			continue
		}
		wantProps, wantReq := map[string]string{}, []string(nil)
		for _, f := range fields {
			wantProps[f.name] = f.canon
			if f.required {
				wantReq = append(wantReq, f.name)
			}
		}
		gotProps := map[string]string{}
		for p, s := range schema.Properties {
			gotProps[p] = s.canon()
		}
		if d := cmp.Diff(wantProps, gotProps); d != "" {
			t.Errorf("%s: properties (-wire +openapi); align the schema with the Go type:\n%s", name, d)
		}
		slices.Sort(wantReq)
		gotReq := slices.Clone(schema.Required)
		slices.Sort(gotReq)
		if d := cmp.Diff(wantReq, gotReq); d != "" {
			t.Errorf("%s: required (-wire +openapi); required is every field without omitempty or omitzero:\n%s", name, d)
		}
	}
	var refs []string
	collectRefs(generic, &refs)
	for _, ref := range refs {
		if name, ok := strings.CutPrefix(ref, responseRef); ok {
			if doc.Comp.Responses[name] == nil {
				t.Errorf("%s: no such response; define it under components.responses", ref)
			}
			continue
		}
		if name, ok := strings.CutPrefix(ref, schemaRefStart); !ok || doc.Comp.Schemas[name] == nil {
			t.Errorf("%s: no such schema; point $ref at %s<name> of a wire type", ref, schemaRefStart)
		}
	}
}

// see SCENARIOS AC-1: the file is OpenAPI 3.0 and its path keys use the mux's {name} syntax under /api/v1.
func TestOpenAPIShape(t *testing.T) {
	doc, _ := loadOpenAPI(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.0.") {
		t.Errorf("openapi = %q; oasdiff reads 3.0.x, keep the file on it", doc.OpenAPI)
	}
	for path := range doc.Paths {
		if !strings.HasPrefix(path, apiPrefix) {
			t.Errorf("path %q is outside %s; the file documents the versioned API only", path, apiPrefix)
		}
	}
}
