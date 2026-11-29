package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	instrText           = "Run the ci.yml steps locally before every push."
	instrFile           = "docs/worker-rules.md"
	ptrInstructionsFile = "/instructions_file"
	ptrInstructions     = "/instructions"
)

// TestInstructions covers SCENARIOS WI-1 to WI-4: a project's instructions or instructions_file are the standing
// rules appended to every worker prompt.
func TestInstructions(t *testing.T) {
	alpha := fileAlpha
	t.Run("WI-1_instructions_and_file_load", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{alpha: alphaYAML + "instructions: |\n  " + instrText + "\n"}))
		p, _ := cfg.Project(projAlpha)
		got, err := p.LoadInstructions()
		if err != nil || got != instrText {
			t.Errorf("LoadInstructions = %q, %v, want %q", got, err, instrText)
		}
		cfg, _ = mustLoad(t, with(map[string]string{alpha: strings.Replace(alphaYAML, "/path/to/alpha", t.TempDir(), 1) +
			"instructions_file: " + instrFile + "\n"}))
		p, _ = cfg.Project(projAlpha)
		writeRepoFile(t, p.Path, instrFile, instrText+"\n\n")
		if got, err := p.LoadInstructions(); err != nil || got != instrText {
			t.Errorf("LoadInstructions(file) = %q, %v, want %q", got, err, instrText)
		}
	})
	t.Run("WI-1_none_set_is_empty", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		p, _ := cfg.Project(projAlpha)
		if got, err := p.LoadInstructions(); err != nil || got != "" {
			t.Errorf("LoadInstructions = %q, %v, want none", got, err)
		}
	})
	t.Run("WI-2_schema_and_known_fields", func(t *testing.T) {
		for _, tc := range []struct {
			name, yaml string
			want       []string
		}{
			{"both_keys", "instructions: a\ninstructions_file: b.md\n", []string{ptrInstructionsFile, "instructions"}},
			{"blank_text", "instructions: \"  \\n \"\n", []string{ptrInstructions, ruleInstructionsBlank}},
			{"empty_text", "instructions: \"\"\n", []string{ptrInstructions}},
			{"absolute_file", "instructions_file: /etc/passwd\n", []string{ptrInstructionsFile}},
			{"escaping_file", "instructions_file: ../x.md\n", []string{ptrInstructionsFile}},
			{"oversize_text", "instructions: " + strings.Repeat("x", MaxInstructionsBytes+1) + "\n",
				[]string{ptrInstructions, ruleInstructionsSize}},
			{"unknown_sibling", "instruction: a\n", []string{"/instruction", "unknown key"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Load(writeTree(t, with(map[string]string{alpha: alphaYAML + tc.yaml})))
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("Load: %v, want ErrInvalid", err)
				}
				for _, w := range tc.want {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q lacks %q", err, w)
					}
				}
			})
		}
	})
	t.Run("WI-3_missing_file_is_an_error", func(t *testing.T) {
		p := Project{Name: projAlpha, Path: t.TempDir(), InstructionsFile: instrFile}
		if _, err := p.LoadInstructions(); !errors.Is(err, ErrInstructions) || !strings.Contains(err.Error(), instrFile) {
			t.Errorf("LoadInstructions = %v, want ErrInstructions naming %s", err, instrFile)
		}
	})
	t.Run("WI-3_empty_file_is_an_error", func(t *testing.T) {
		p := Project{Name: projAlpha, Path: t.TempDir(), InstructionsFile: instrFile}
		writeRepoFile(t, p.Path, instrFile, "\n")
		if _, err := p.LoadInstructions(); !errors.Is(err, ErrInstructions) {
			t.Errorf("LoadInstructions = %v, want ErrInstructions", err)
		}
	})
	t.Run("WI-4_size_limit_on_the_file", func(t *testing.T) {
		p := Project{Name: projAlpha, Path: t.TempDir(), InstructionsFile: instrFile}
		writeRepoFile(t, p.Path, instrFile, strings.Repeat("x", MaxInstructionsBytes+1))
		if _, err := p.LoadInstructions(); !errors.Is(err, ErrInstructions) {
			t.Errorf("LoadInstructions = %v, want ErrInstructions", err)
		}
	})
	t.Run("WI-4_file_cannot_leave_the_repo", func(t *testing.T) {
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("s"), 0o600); err != nil {
			t.Fatal(err)
		}
		p := Project{Name: projAlpha, Path: t.TempDir(), InstructionsFile: instrFile}
		if err := os.MkdirAll(filepath.Join(p.Path, "docs"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(p.Path, instrFile)); err != nil {
			t.Fatal(err)
		}
		if _, err := p.LoadInstructions(); !errors.Is(err, ErrInstructions) {
			t.Errorf("LoadInstructions = %v, want ErrInstructions for a link out of the repo", err)
		}
	})
}

func writeRepoFile(t *testing.T, repo, rel, body string) {
	t.Helper()
	path := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
