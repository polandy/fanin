package config

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/config/schema"
	"github.com/polandy/fanin/internal/palette"
)

// TestLoadColorUI4 covers SCENARIOS UI-4: color in a project file overrides the derived colour; without it the
// colour comes from the name.
func TestLoadColorUI4(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "color: orange\n"}))
	alpha, _ := cfg.Project(projAlpha)
	beta, _ := cfg.Project("beta")
	if alpha.Color != palette.Orange || beta.Color != "" {
		t.Fatalf("color alpha = %q, beta = %q; want %q and none", alpha.Color, beta.Color, palette.Orange)
	}
	for _, tc := range []struct {
		p    Project
		want string
	}{{alpha, palette.Orange}, {beta, palette.Derived("beta")}} {
		got, err := tc.p.EffectiveColor()
		if err != nil || got != tc.want {
			t.Errorf("%s EffectiveColor = %q, %v; want %q", tc.p.Name, got, err, tc.want)
		}
	}
}

// TestLoadRefusesABadColorUI5 covers SCENARIOS UI-5: an override that is no palette name fails with the file and
// key named and the allowed names listed.
func TestLoadRefusesABadColorUI5(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"UI-5_unknown_name", "red"},
		{"UI-5_empty", `""`},
		{"UI-5_wrong_case", "Blue"},
		{"UI-5_not_a_string", "3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "color: " + tc.value + "\n"})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load: %v, want ErrInvalid", err)
			}
			for _, s := range []string{fileAlpha, "/color", palette.Cyan} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not name %q", err, s)
				}
			}
		})
	}
	_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "  color: blue\n"})))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ptrDefaults) {
		t.Errorf("color under defaults: %v, want ErrInvalid naming %s", err, ptrDefaults)
	}
}

// TestColorSchemaMatchesPaletteUI5 covers SCENARIOS UI-5: the schema enum is the palette, in palette order.
func TestColorSchemaMatchesPaletteUI5(t *testing.T) {
	raw, err := schema.FS.ReadFile(schemaProject)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties struct {
			Color struct {
				Enum []string `json:"enum"`
			} `json:"color"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(palette.Names(), doc.Properties.Color.Enum); diff != "" {
		t.Errorf("%s color enum (-palette +schema):\n%s", schemaProject, diff)
	}
}
