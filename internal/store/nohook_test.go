package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The only non-test sources that may name the store hooks: its definition and the test helpers.
var writeHookHomes = map[string]bool{"internal/store/store.go": true, "internal/storetest/storetest.go": true}

// see SCENARIOS SQ-16
func TestNoWriteHookInProduction(t *testing.T) {
	t.Run("SQ-16_no_production_source_reaches_the_write_hook", func(t *testing.T) {
		root := filepath.Join("..", "..")
		for _, dir := range []string{"cmd", "internal", "pkg"} {
			err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
					return err
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				src := string(b)
				if !writeHookHomes[filepath.ToSlash(rel)] &&
					(strings.Contains(src, "WithWriteHook") || strings.Contains(src, "WithReadHook") || strings.Contains(src, `"github.com/polandy/fanin/internal/storetest"`)) {
					t.Errorf("%s names a test-only store hook or imports internal/storetest", rel)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	})
}
