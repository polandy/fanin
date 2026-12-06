package main

import "github.com/polandy/fanin/internal/api/wire"

// rateLimits lists the forge accounts that wait out a rate limit, for status and overview.
func (f *forges) rateLimits() []wire.ForgeLimit {
	var out []wire.ForgeLimit
	if f == nil || f.res == nil {
		return out
	}
	for _, l := range f.res.RateLimits() {
		out = append(out, wire.ForgeLimit{Forge: l.Forge, Until: l.Until})
	}
	return out
}
