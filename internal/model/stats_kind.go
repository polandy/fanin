package model

import (
	"math"
	"strings"
	"time"
)

// TokenKind is one of the four kinds of tokens a ledger row counts.
type TokenKind string

// The token kinds, in the order of TokenKinds.
const (
	KindInput      TokenKind = "input"
	KindCacheWrite TokenKind = "cache_write"
	KindCacheRead  TokenKind = "cache_read"
	KindOutput     TokenKind = "output"
)

// TokenKinds lists the kinds in display order.
var TokenKinds = []TokenKind{KindInput, KindCacheWrite, KindCacheRead, KindOutput}

// kindSep joins a model and a kind in a rollup dimension; the kind never holds it, so the last one splits.
const kindSep = "/"

// Of is the tokens of kind k in c.
func (k TokenKind) Of(c TokenCount) int64 {
	switch k {
	case KindInput:
		return c.Input
	case KindCacheWrite:
		return c.CacheCreation
	case KindCacheRead:
		return c.CacheRead
	}
	return c.Output
}

// with is c with the tokens of kind k set to n.
func (k TokenKind) with(c TokenCount, n int64) TokenCount {
	switch k {
	case KindInput:
		c.Input = n
	case KindCacheWrite:
		c.CacheCreation = n
	case KindCacheRead:
		c.CacheRead = n
	default:
		c.Output = n
	}
	return c
}

// priceOf is the USD per million tokens of kind k at p.
func (k TokenKind) priceOf(p ListPrice) float64 {
	switch k {
	case KindInput:
		return p.Input
	case KindCacheWrite:
		return p.CacheWrite
	case KindCacheRead:
		return p.CacheRead
	}
	return p.Output
}

// KindDimension is the rollup dimension of model's tokens of kind k.
func KindDimension(model string, k TokenKind) string { return model + kindSep + string(k) }

// splitKind reads a KindDimension back; false when dim holds no known kind.
func splitKind(dim string) (string, TokenKind, bool) {
	i := strings.LastIndex(dim, kindSep)
	if i < 0 {
		return "", "", false
	}
	k := TokenKind(dim[i+len(kindSep):])
	for _, known := range TokenKinds {
		if k == known {
			return dim[:i], k, true
		}
	}
	return "", "", false
}

// ToMicroUSD rounds usd to whole micro-USD.
func ToMicroUSD(usd float64) int64 { return int64(math.Round(usd * MicroUSD)) }

type rolledKey struct {
	start          time.Time
	project, model string
}

// RolledTokens turns the token rollup rows (MetricTokensKind, MetricTokensUnpriced, MetricUSDEq) of the buckets into
// ledger rows without a task, at each bucket's start: one priced row and one unpriced row per bucket, project and
// model, so the sums equal those of the rows they came from (SCENARIOS SF-54). Other metrics are ignored.
func RolledTokens(rows []RollupRow) []TokenRow {
	type acc struct {
		all, unpriced TokenCount
		micro         int64
		priced        bool
	}
	by := map[rolledKey]*acc{}
	var order []rolledKey
	get := func(k rolledKey) *acc {
		a := by[k]
		if a == nil {
			a = &acc{}
			by[k] = a
			order = append(order, k)
		}
		return a
	}
	for _, r := range rows {
		switch r.Metric {
		case MetricTokensKind, MetricTokensUnpriced:
			m, kind, ok := splitKind(r.Dimension)
			if !ok {
				continue
			}
			a := get(rolledKey{r.Start, r.Project, m})
			if r.Metric == MetricTokensKind {
				a.all = kind.with(a.all, kind.Of(a.all)+r.Sum)
			} else {
				a.unpriced = kind.with(a.unpriced, kind.Of(a.unpriced)+r.Sum)
			}
		case MetricUSDEq:
			a := get(rolledKey{r.Start, r.Project, r.Dimension})
			a.micro += r.Sum
			a.priced = a.priced || r.Count > 0
		}
	}
	var out []TokenRow
	for _, k := range order {
		a := by[k]
		priced := TokenCount{Input: a.all.Input - a.unpriced.Input,
			CacheCreation: a.all.CacheCreation - a.unpriced.CacheCreation,
			CacheRead:     a.all.CacheRead - a.unpriced.CacheRead, Output: a.all.Output - a.unpriced.Output}
		if a.priced || priced.Total() > 0 {
			usd := float64(a.micro) / MicroUSD
			out = append(out, TokenRow{Project: k.project, Model: k.model, At: k.start, Count: priced,
				Billable: priced.Billable(), USD: &usd})
		}
		if a.unpriced.Total() > 0 {
			out = append(out, TokenRow{Project: k.project, Model: k.model, At: k.start, Count: a.unpriced,
				Billable: a.unpriced.Billable()})
		}
	}
	return out
}
