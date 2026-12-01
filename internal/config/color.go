package config

import "github.com/polandy/fanin/internal/palette"

// EffectiveColor is the project's colour: its color override, else the one derived from its name (UI-4, UI-5).
func (p Project) EffectiveColor() (string, error) {
	return palette.Of(p.Name, p.Color)
}
