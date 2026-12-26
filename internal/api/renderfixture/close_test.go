package renderfixture

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
)

// see SCENARIOS SW-24
func TestSW24_CloseRemovesBothDirectories(t *testing.T) {
	fx := loadTestFixture(t)
	if _, err := fx.Handler(Token); err != nil {
		t.Fatal(err)
	}
	dirs := slices.Clone(fx.temp)
	if len(dirs) != 2 {
		t.Fatalf("directories = %v, want the runs and the state directory", dirs)
	}
	for range 2 {
		if err := fx.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s after Close: %v, want gone", dir, err)
		}
	}
}
