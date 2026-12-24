// Package sourcerules holds the fixture tests of scripts/check-source-rules.sh.
package sourcerules

import "testing"

func TestPass(*testing.T) {}

func TestFail(t *testing.T) { t.Fatal("fails on purpose") }

func TestSkip(t *testing.T) { t.Skip("skips on purpose") }
