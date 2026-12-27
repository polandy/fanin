package config

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"gopkg.in/yaml.v3"
)

// The kind names of kindsYAML.
const (
	kindClaude   = "claude"
	kindHeadless = "headless"
)

// TestPermissionModeRulesPM16: see SCENARIOS PM-16. The schema alone and the Go check alone give the same verdict.
func TestPermissionModeRulesPM16(t *testing.T) {
	mode := func(m string) func(string) string {
		return replaced("    default_model:", "    permission_mode: "+m+"\n    default_model:")
	}
	claudeEntry := "  " + kindClaude + ":\n    runtime: herdr\n    models: [sonnet]\n    default_model: sonnet\n"
	for _, tc := range []struct {
		name  string
		entry string
		kind  string
		ok    bool
	}{
		{name: "PM-16_endpoint_without_mode", entry: endpointEntry, kind: endpointKind, ok: true},
		{name: "PM-16_endpoint_dontAsk", entry: mode("dontAsk")(endpointEntry), kind: endpointKind, ok: true},
		{name: "PM-16_endpoint_auto", entry: mode("auto")(endpointEntry), kind: endpointKind},
		{name: "PM-16_endpoint_unknown", entry: mode("bypassPermissions")(endpointEntry), kind: endpointKind},
		{name: "PM-16_claude_without_mode", entry: claudeEntry, kind: kindClaude, ok: true},
		{name: "PM-16_claude_auto", entry: mode("auto")(claudeEntry), kind: kindClaude, ok: true},
		{name: "PM-16_claude_dontAsk", entry: mode("dontAsk")(claudeEntry), kind: kindClaude, ok: true},
		{name: "PM-16_claude_unknown", entry: mode("plan")(claudeEntry), kind: kindClaude},
		{name: "PM-16_claude_wrong_case", entry: mode("Auto")(claudeEntry), kind: kindClaude},
		{name: "PM-16_opencode", entry: "  opencode:\n    runtime: herdr\n    permission_mode: dontAsk\n", kind: WorkerKindOpencode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := "kinds:\n" + tc.entry
			var raw map[string]any
			if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
				t.Fatal(err)
			}
			if err := validateDoc(schemaWorkerKinds, raw); (err == nil) != tc.ok {
				t.Errorf("schema: %v, want ok=%t", err, tc.ok)
			}
			var f kindsFile
			if err := yaml.Unmarshal([]byte(doc), &f); err != nil {
				t.Fatal(err)
			}
			err := checkPermissionMode(fileWorkerKinds, tc.kind, f.Kinds[tc.kind])
			if (err == nil) != tc.ok {
				t.Errorf("go: %v, want ok=%t", err, tc.ok)
			}
			if err != nil && (!errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "/kinds/"+tc.kind+"/permission_mode")) {
				t.Errorf("go: %v, want ErrInvalid at /kinds/%s/permission_mode", err, tc.kind)
			}
		})
	}
}

// TestPermissionModeRefusedAtLoadPM16: see SCENARIOS PM-16. A refused mode refuses the whole config.
func TestPermissionModeRefusedAtLoadPM16(t *testing.T) {
	for _, tc := range []struct{ name, kinds string }{
		{"PM-16_endpoint_auto", endpointKinds(replaced("    default_model:", "    permission_mode: auto\n    default_model:"))},
		{"PM-16_unknown", strings.Replace(kindsYAML, "    default_model: sonnet\n",
			"    default_model: sonnet\n    permission_mode: yolo\n", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: tc.kinds}))); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v; want ErrInvalid", err)
			}
		})
	}
}

// TestPermissionModeDefaultsPM16: see SCENARIOS PM-16 and MC-13. A Claude kind runs auto, an endpoint kind dontAsk.
func TestPermissionModeDefaultsPM16(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil)}))
	for kind, want := range map[string]model.PermissionMode{
		kindClaude: model.PermissionAuto, kindHeadless: model.PermissionAuto, endpointKind: model.PermissionDontAsk,
	} {
		if got := cfg.WorkerKinds[kind].Permission(); got != want {
			t.Errorf("kind %s: Permission() = %q; want %q", kind, got, want)
		}
	}
	set := WorkerKind{PermissionMode: model.PermissionDontAsk}
	if got := set.Permission(); got != model.PermissionDontAsk {
		t.Errorf("a set mode: Permission() = %q; want dontAsk", got)
	}
}

// TestPermissionModeSchemaEnumPM16: see SCENARIOS PM-16. The schema lists exactly model.PermissionModes.
func TestPermissionModeSchemaEnumPM16(t *testing.T) {
	for _, m := range model.PermissionModes {
		var doc map[string]any
		if err := yaml.Unmarshal([]byte("kinds:\n  "+kindClaude+":\n    runtime: herdr\n    permission_mode: "+string(m)+"\n"),
			&doc); err != nil {
			t.Fatal(err)
		}
		if err := validateDoc(schemaWorkerKinds, doc); err != nil {
			t.Errorf("schema refuses %q: %v", m, err)
		}
	}
	if !slices.Contains(model.PermissionModes, model.PermissionAuto) ||
		!slices.Contains(model.PermissionModes, model.PermissionDontAsk) {
		t.Errorf("PermissionModes = %v; want auto and dontAsk", model.PermissionModes)
	}
}
