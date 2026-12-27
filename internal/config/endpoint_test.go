package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"gopkg.in/yaml.v3"
)

const (
	endpointKind = "local"
	endpointURL  = "http://127.0.0.1:8080"
	aliasBig     = "big"
	secretValue  = "sk-hunter2"
	aliasSmall   = "small"
	ptrModel     = "/model"
	ptrShapePR   = "/model_rules/shapes/pr"
	ptrUpgrade   = "/model_rules/upgrade"
	// endpointBlock is a complete endpoint block; its key_file does not exist, so a load that read it would fail.
	endpointBlock = `      base_url: http://127.0.0.1:8080
      host: local
      models: {big: vendor/big-1, small: vendor/small-1}
      key_file: /srv/fanin/secrets/absent-key
      config_dir: /srv/fanin/claude-local
`
	endpointEntry = `  local:
    runtime: herdr
    default_model: small
    endpoint:
` + endpointBlock
)

// endpointKinds is kindsYAML with the endpoint kind added; edit changes its entry.
func endpointKinds(edit func(string) string) string {
	entry := endpointEntry
	if edit != nil {
		entry = edit(entry)
	}
	return strings.Replace(kindsYAML, "picker:", entry+"picker:", 1)
}

func replaced(old, repl string) func(string) string {
	return func(s string) string { return strings.Replace(s, old, repl, 1) }
}

// TestEndpointLoadsMC9: see SCENARIOS MC-9. The aliases of endpoint.models are the kind's models.
func TestEndpointLoadsMC9(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil)}))
	want := WorkerKind{Runtime: RuntimeHerdr, Models: []string{aliasBig, aliasSmall}, DefaultModel: aliasSmall,
		Endpoint: &Endpoint{BaseURL: endpointURL, Models: map[string]string{aliasBig: "vendor/big-1", "small": "vendor/small-1"},
			KeyFile: "/srv/fanin/secrets/absent-key", ConfigDir: "/srv/fanin/claude-local", Host: HostLocal}}
	if diff := cmp.Diff(want, cfg.WorkerKinds[endpointKind]); diff != "" {
		t.Errorf("kind (-want +got):\n%s", diff)
	}
}

// TestEndpointRulesMC10: see SCENARIOS MC-10 and MC-11. The schema alone and the Go check alone give the same verdict.
func TestEndpointRulesMC10(t *testing.T) {
	url := func(u string) func(string) string { return replaced(endpointURL, "'"+u+"'") }
	for _, tc := range []struct {
		name string
		kind string
		edit func(string) string
		ok   bool
	}{
		{name: "MC-9_complete", ok: true},
		{name: "MC-9_without_key_file", ok: true, edit: replaced("      key_file: /srv/fanin/secrets/absent-key\n", "")},
		{name: "MC-9_headless", ok: true, edit: replaced("runtime: herdr", "runtime: headless")},
		{name: "MC-10_https_remote", ok: true, edit: url("https://models.example.com/anthropic")},
		{name: "MC-10_https_port", ok: true, edit: url("https://models.example.com:8443")},
		{name: "MC-10_http_localhost", ok: true, edit: url("http://localhost:11434/")},
		{name: "MC-10_http_loopback_net", ok: true, edit: url("http://127.8.9.10")},
		{name: "MC-10_http_loopback_v6", ok: true, edit: url("http://[::1]:8080/v")},
		{name: "MC-10_http_remote", edit: url("http://models.example.com")},
		{name: "MC-10_http_remote_address", edit: url("http://198.51.100.4:8080")},
		{name: "MC-10_http_unspecified", edit: url("http://0.0.0.0:8080")},
		{name: "MC-10_http_name_like_loopback", edit: url("http://127.0.0.1.example.com")},
		{name: "MC-10_http_bad_octet", edit: url("http://127.0.0.300")},
		{name: "MC-10_http_v4_mapped", edit: url("http://[::ffff:127.0.0.1]")},
		{name: "MC-10_other_scheme", edit: url("ftp://127.0.0.1")},
		{name: "MC-10_no_scheme", edit: url("127.0.0.1:8080")},
		{name: "MC-10_no_host", edit: url("https://:443")},
		{name: "MC-10_empty", edit: url("")},
		{name: "MC-10_bad_port", edit: url("https://models.example.com:abc")},
		{name: "MC-10_highest_port", ok: true, edit: url("https://models.example.com:65535")},
		{name: "MC-10_port_too_high", edit: url("https://models.example.com:65536")},
		{name: "MC-10_port_far_too_high", edit: url("http://localhost:99999")},
		{name: "MC-10_user_info", edit: url("https://user:pw@example.com")},
		{name: "MC-10_query", edit: url("https://models.example.com/?key=x")},
		{name: "MC-10_fragment", edit: url("https://models.example.com/#x")},
		{name: "MC-10_space_in_path", edit: url("https://models.example.com/a b")},
		{name: "MC-10_bad_escape", edit: url("https://models.example.com/%zz")},
		{name: "MC-11_no_base_url", edit: replaced("      base_url: "+endpointURL+"\n", "")},
		{name: "MC-11_no_models", edit: replaced("      models: {big: vendor/big-1, small: vendor/small-1}\n", "")},
		{name: "MC-11_empty_models", edit: replaced("{big: vendor/big-1, small: vendor/small-1}", "{}")},
		{name: "MC-11_empty_model_id", edit: replaced("vendor/big-1", "''")},
		{name: "MC-11_empty_alias", edit: replaced("big:", "'':")},
		{name: "MC-11_no_config_dir", edit: replaced("      config_dir: /srv/fanin/claude-local\n", "")},
		{name: "MC-11_relative_config_dir", edit: replaced("/srv/fanin/claude-local", secretValue)},
		{name: "MC-11_relative_key_file", edit: replaced("/srv/fanin/secrets/absent-key", secretValue)},
		{name: "MC-11_home_key_file", edit: replaced("/srv/fanin/secrets/absent-key", "~/key")},
		{name: "MC-11_unknown_key", edit: replaced("      config_dir:", "      api_key: x\n      config_dir:")},
		{name: "MC-11_models_beside_endpoint", edit: replaced("    default_model", "    models: [big]\n    default_model")},
		{name: "MC-11_opencode", kind: WorkerKindOpencode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.kind
			if name == "" {
				name = endpointKind
			}
			entry := endpointEntry
			if tc.edit != nil {
				entry = tc.edit(entry)
				if entry == endpointEntry {
					t.Fatal("edit changed nothing")
				}
			}
			entry = strings.Replace(entry, "  "+endpointKind+":", "  "+name+":", 1)
			doc := "kinds:\n" + entry

			var raw map[string]any
			if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
				t.Fatal(err)
			}
			schemaErr := validateDoc(schemaWorkerKinds, raw)
			if (schemaErr == nil) != tc.ok {
				t.Errorf("schema: %v, want ok=%t", schemaErr, tc.ok)
			}
			if tc.name == "MC-11_unknown_key" {
				return // the Go side of an unknown key is the strict decode, not checkEndpoint
			}
			var f kindsFile
			if err := yaml.Unmarshal([]byte(doc), &f); err != nil {
				t.Fatal(err)
			}
			goErr := checkEndpoint(fileWorkerKinds, name, f.Kinds[name])
			if (goErr == nil) != tc.ok {
				t.Errorf("go: %v, want ok=%t", goErr, tc.ok)
			}
			if goErr != nil && strings.Contains(goErr.Error(), secretValue) {
				t.Errorf("go: error repeats a value: %v", goErr)
			}
			if goErr != nil && !errors.Is(goErr, ErrInvalid) {
				t.Errorf("go: %v, want ErrInvalid", goErr)
			}
		})
	}
}

// TestEndpointUnknownKeyMC11: see SCENARIOS MC-11. The strict decode refuses an unknown endpoint key.
func TestEndpointUnknownKeyMC11(t *testing.T) {
	var f kindsFile
	err := decodeStrict(fileWorkerKinds, map[string]any{"kinds": map[string]any{endpointKind: map[string]any{
		"runtime": "herdr", "endpoint": map[string]any{"api_key": "x"}}}}, &f)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("decodeStrict = %v; want ErrInvalid", err)
	}
}

// TestEndpointRefusedAtLoadMC10: see SCENARIOS MC-10 and MC-11. A bad block refuses the whole config and no error
// repeats the URL, whatever else is wrong with the kind.
func TestEndpointRefusedAtLoadMC10(t *testing.T) {
	const secretURL = "'https://user:hunter2@example.com'"
	withSecret := replaced(endpointURL, secretURL)
	also := func(old, repl string) string {
		return endpointKinds(func(e string) string { return replaced(old, repl)(withSecret(e)) })
	}
	for _, tc := range []struct{ name, kinds string }{
		{"MC-10_only_the_url", endpointKinds(withSecret)},
		{"MC-10_no_config_dir", also("      config_dir: /srv/fanin/claude-local\n", "")},
		{"MC-10_models_beside_endpoint", also("    default_model", "    models: [big]\n    default_model")},
		{"MC-10_opencode", strings.Replace(endpointKinds(withSecret), "  opencode:\n    runtime: herdr\n", "", 1)},
		{"MC-10_string_endpoint", endpointKinds(replaced("    endpoint:\n"+endpointBlock, "    endpoint: "+secretURL+"\n"))},
		{"MC-10_string_kind", endpointKinds(replaced(endpointEntry, "  local: "+secretURL+"\n"))},
		{"MC-10_url_as_runtime", endpointKinds(replaced("runtime: herdr", "runtime: "+secretURL))},
		{"MC-10_url_at_kind_level", also("    default_model: small\n", "    base_url: "+secretURL+"\n    usage: 1\n")},
		{"MC-10_key_as_key_file", endpointKinds(replaced("/srv/fanin/secrets/absent-key", secretValue))},
		{"MC-10_key_as_config_dir", endpointKinds(replaced("/srv/fanin/claude-local", secretValue))},
		{"MC-10_key_as_recheck", endpointKinds(replaced("    default_model: small\n", "    default_model: small\n"+
			"    usage: {command: [u], five_hour_tokens: 1, weekly_tokens: 1, need_tokens: 1, recheck: "+secretValue+"}\n"))},
		{"MC-10_flow_key_without_space", endpointKinds(replaced("    endpoint:\n"+endpointBlock,
			"    endpoint: {base_url:https://user:hunter2@example.com}\n"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kinds := tc.kinds
			if tc.name == "MC-10_opencode" {
				kinds = strings.Replace(kinds, "  "+endpointKind+":", "  "+WorkerKindOpencode+":", 1)
			}
			_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: kinds})))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "/kinds/") {
				t.Fatalf("Load = %v; want ErrInvalid naming the kind", err)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error repeats the URL: %v", err)
			}
		})
	}
}

// TestEndpointModelRulesMC12: see SCENARIOS MC-12. A rule, default or project model the endpoint does not list is refused.
func TestEndpointModelRulesMC12(t *testing.T) {
	const alpha = "worker_kind: local\n"
	for _, tc := range []struct {
		name, kinds, project, ptr string
	}{
		{"MC-12_shape_rule", endpointKinds(nil), "model_rules: {shapes: {pr: sonnet}}\n", ptrShapePR},
		{"MC-12_upgrade_rule", endpointKinds(nil), "model_rules: {upgrade: sonnet}\n", ptrUpgrade},
		{"MC-12_project_model", endpointKinds(nil), "model: sonnet\n", ptrModel},
		{"MC-12_default_model", endpointKinds(replaced("default_model: small", "default_model: sonnet")), "",
			"/kinds/local/default_model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: tc.kinds,
				fileAlpha: alphaYAML + alpha + tc.project})))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.ptr) {
				t.Fatalf("Load = %v; want ErrInvalid at %s", err, tc.ptr)
			}
		})
	}
	t.Run("MC-12_listed_models_load_and_are_chosen", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil),
			fileAlpha: alphaYAML + alpha + "model_rules: {upgrade: big}\n"}))
		p, _ := cfg.Project("alpha")
		got, err := cfg.ChooseModel(p, ModelFacts{Upgrade: true})
		if err != nil || got != (ModelChoice{Model: aliasBig, Rule: RuleFlag}) {
			t.Errorf("ChooseModel = %+v, %v; want big by flag", got, err)
		}
	})
}

// TestKindWithoutEndpointUnchangedMC13: see SCENARIOS MC-13. Adding an endpoint kind leaves every other kind alone.
func TestKindWithoutEndpointUnchangedMC13(t *testing.T) {
	before, _ := mustLoad(t, baseTree())
	after, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil)}))
	want := WorkerKind{Runtime: RuntimeHerdr, Models: []string{"haiku", modelSonnet, "opus"}, DefaultModel: modelSonnet}
	if diff := cmp.Diff(want, before.WorkerKinds["claude"]); diff != "" {
		t.Errorf("claude (-want +got):\n%s", diff)
	}
	delete(after.WorkerKinds, endpointKind)
	if diff := cmp.Diff(before.WorkerKinds, after.WorkerKinds); diff != "" {
		t.Errorf("kinds (-without +with):\n%s", diff)
	}
}

// TestExampleEndpointMC15: see SCENARIOS MC-15. The shipped example names an endpoint kind and loads.
func TestExampleEndpointMC15(t *testing.T) {
	dir := filepath.Join("..", "..", "config", "examples")
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("config/examples: %v", err)
	}
	for _, k := range cfg.WorkerKinds {
		if k.Endpoint != nil {
			return
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, fileWorkerKinds))
	t.Fatalf("no endpoint kind in the example (%v):\n%s", err, raw)
}
