// Package mainfail holds a fixture whose test passes while its test binary fails.
package mainfail

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	m.Run()
	os.Exit(1)
}

func TestPass(*testing.T) {}
