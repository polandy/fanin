package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
	"gopkg.in/yaml.v3"
)

const (
	tierKey     = "x-fanin-auth"
	tierPublic  = "public"
	tierRead    = "read"
	tierOwner   = "owner"
	tierQueue   = "queue"
	tierConfirm = "confirm"
	tierRun     = "run"
	tierHook    = "webhook"
	specPath    = "/api/v1/openapi.yaml"
	schemaPre   = "#/components/schemas/"
)

// tierOf is the auth tier the spec names for a route: the GET guard is "read", a command's token is its Auth.
func tierOf(method string, a Auth) string {
	switch {
	case a == AuthPublic:
		return tierPublic
	case a == AuthRun:
		return tierRun
	case a == AuthQueue:
		return tierQueue
	case a == AuthConfirm:
		return tierConfirm
	case a == AuthWebhook:
		return tierHook
	case method == http.MethodGet:
		return tierRead
	}
	return tierOwner
}

// specTiers maps "METHOD path" to the x-fanin-auth of each operation of the spec ("" when it has none).
func specTiers(t *testing.T, generic any) map[string]string {
	t.Helper()
	out := map[string]string{}
	paths, _ := generic.(map[string]any)["paths"].(map[string]any)
	for path, item := range paths {
		for method, op := range item.(map[string]any) {
			tier, _ := op.(map[string]any)[tierKey].(string)
			out[strings.ToUpper(method)+" "+path] = tier
		}
	}
	return out
}

// routeTiers maps "METHOD path" to the tier of each /api/v1 route of reg.
func routeTiers(reg *Registry) map[string]string {
	out := map[string]string{}
	for _, rt := range reg.Routes() {
		method, path, _ := strings.Cut(rt.Pattern, " ")
		if strings.HasPrefix(path, apiPrefix) {
			out[method+" "+path] = tierOf(method, rt.Auth)
		}
	}
	return out
}

// see SCENARIOS AP-1: the spec is served from the binary, byte for byte, with no token.
func TestOpenAPIServedWithoutTokenAP1(t *testing.T) {
	e := newEnv(t)
	resp := e.do(t, http.MethodGet, specPath, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200 without a token", specPath, resp.StatusCode)
	}
	want, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != string(want) {
		t.Errorf("GET %s body differs from %s", specPath, openAPIPath)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/yaml") {
		t.Errorf("Content-Type = %q, want application/yaml", ct)
	}
}

// see SCENARIOS AP-2: the routes and the auth tier of each equal the spec's.
func TestOpenAPITiersMatchRegistryAP2(t *testing.T) {
	_, generic := loadOpenAPI(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	if d := cmp.Diff(routeTiers(reg), specTiers(t, generic)); d != "" {
		t.Errorf("(method path: tier) of the registry (-) against %s (+); give the operation %s: <tier>:\n%s",
			openAPIPath, tierKey, d)
	}
}

// see SCENARIOS AP-2: a route added to the registry without a spec entry fails the drift check.
func TestOpenAPIDriftCatchesAnUndocumentedRouteAP2(t *testing.T) {
	_, generic := loadOpenAPI(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	reg.Add(Route{Pattern: "GET /api/v1/not-in-the-spec", Handler: nil})
	if cmp.Diff(routeTiers(reg), specTiers(t, generic)) == "" {
		t.Error("a registry route without a spec entry passed the drift check")
	}
}

// validate checks v against the schema subset the spec uses and returns the first mismatch ("" when it fits).
func validate(schemas map[string]any, s map[string]any, v any, at string) string {
	if ref, ok := s["$ref"].(string); ok {
		target, ok := schemas[strings.TrimPrefix(ref, schemaPre)].(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: unresolved %s", at, ref)
		}
		return validate(schemas, target, v, at)
	}
	for k := range s {
		if !slices.Contains([]string{"type", "format", "nullable", "items", "properties", "required",
			"additionalProperties", "description", "title", "minimum"}, k) {
			return fmt.Sprintf("%s: keyword %q is outside the validator's subset; teach validate about it", at, k)
		}
	}
	if v == nil {
		if s["nullable"] == true {
			return ""
		}
		return at + ": null where the schema is not nullable"
	}
	switch s["type"] {
	case kindString:
		str, ok := v.(string)
		if !ok {
			return fmt.Sprintf("%s: %T, want string", at, v)
		}
		if _, err := time.Parse(time.RFC3339, str); s["format"] == kindDateTime && err != nil {
			return fmt.Sprintf("%s: %q is no date-time", at, str)
		}
	case kindInteger, "number":
		n, ok := v.(float64)
		if !ok {
			return fmt.Sprintf("%s: %T, want number", at, v)
		}
		if s["type"] == kindInteger && n != float64(int64(n)) {
			return fmt.Sprintf("%s: %v is no integer", at, n)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Sprintf("%s: %T, want boolean", at, v)
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Sprintf("%s: %T, want array", at, v)
		}
		item, _ := s["items"].(map[string]any)
		for i, el := range arr {
			if msg := validate(schemas, item, el, fmt.Sprintf("%s[%d]", at, i)); msg != "" {
				return msg
			}
		}
	case "object":
		return validateObject(schemas, s, v, at)
	default:
		return fmt.Sprintf("%s: schema type %v is outside the validator's subset", at, s["type"])
	}
	return ""
}

func validateObject(schemas map[string]any, s map[string]any, v any, at string) string {
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Sprintf("%s: %T, want object", at, v)
	}
	props, _ := s["properties"].(map[string]any)
	req, _ := s["required"].([]any)
	for _, r := range req {
		if _, ok := obj[r.(string)]; !ok {
			return fmt.Sprintf("%s: required %q is missing", at, r)
		}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		sub, known := props[k].(map[string]any)
		if !known {
			sub, known = s["additionalProperties"].(map[string]any)
		}
		if !known {
			return fmt.Sprintf("%s.%s: property is not in the schema", at, k)
		}
		if msg := validate(schemas, sub, obj[k], at+"."+k); msg != "" {
			return msg
		}
	}
	return ""
}

func specSchemas(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

// see SCENARIOS AP-3: the validator itself rejects a wrong kind, a missing required field and an unknown property.
func TestSchemaValidatorRejectsMismatchesAP3(t *testing.T) {
	schemas := specSchemas(t)
	for name, body := range map[string]string{
		"wrong kind":       `{"questions": {}}`,
		"missing required": `{}`,
		"unknown property": `{"questions": [], "extra": 1}`,
		"bad element":      `{"questions": [{"id": 5}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var v any
			if err := json.Unmarshal([]byte(body), &v); err != nil {
				t.Fatal(err)
			}
			if validate(schemas, map[string]any{"$ref": schemaPre + "Questions"}, v, "$") == "" {
				t.Errorf("%s passed the Questions schema", body)
			}
		})
	}
}

// see SCENARIOS AP-3: the real answers for snapshot, tasks and questions validate against the spec's schemas.
func TestResponsesMatchSchemasAP3(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.Kinds, c.ProjectInfo = testKinds, testProjectInfo })
	fill(t, e)
	schemas := specSchemas(t)
	for path, schema := range map[string]string{
		apiPrefix + "snapshot":  "Snapshot",
		apiPrefix + "tasks":     "Tasks",
		apiPrefix + "questions": "Questions",
	} {
		t.Run(schema, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, path, ownerToken, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", path, resp.StatusCode)
			}
			var v any
			if err := json.Unmarshal(resp.Body, &v); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if msg := validate(schemas, map[string]any{"$ref": schemaPre + schema}, v, "$"); msg != "" {
				t.Errorf("GET %s against %s: %s; fix the schema in %s or the handler", path, schema, msg, openAPIPath)
			}
		})
	}
}

var specWord = regexp.MustCompile(`[a-z0-9_]+`)

// see SCENARIOS SF-60 and SF-61: every metric parameter names each measure, and by names each measure it splits by cause.
func TestOpenAPIStatsParamsNameTheMeasuresSF61(t *testing.T) {
	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatalf("read the API contract: %v", err)
	}
	var doc struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct{ Name, Description string } `yaml:"parameters"`
			} `yaml:"get"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", openAPIPath, err)
	}
	seen := map[string]int{}
	for path, ops := range doc.Paths {
		for _, p := range ops.Get.Parameters {
			var want []model.Measure
			switch p.Name {
			case "metric":
				want = model.Measures
			case "by":
				for _, m := range model.Measures {
					if _, err := model.ParseDimension(m, string(model.DimCause)); err == nil {
						want = append(want, m)
					}
				}
			default:
				continue
			}
			seen[p.Name]++
			words := specWord.FindAllString(p.Description, -1)
			for _, m := range want {
				if !slices.Contains(words, string(m)) {
					t.Errorf("GET %s: parameter %s does not name %q; add it to the description", path, p.Name, m)
				}
			}
		}
	}
	if seen["metric"] == 0 || seen["by"] == 0 {
		t.Fatalf("parameters checked = %v; want metric and by parameters", seen)
	}
}
