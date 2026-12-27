package config

import (
	"errors"
	"fmt"
)

// Chain is how a project runs tasks with an after task (SCENARIOS CH-118).
type Chain struct {
	// Stack lets a task start on the PR branch of its only unfinished after task while that one gates.
	Stack bool `yaml:"stack"`
}

// ErrChainStack refuses chain.stack: true until fanin holds the PR of a stacked task back.
var ErrChainStack = errors.New("chain.stack is not available")

// validateChain refuses chain.stack: true, in the defaults and in a project alike (SCENARIOS CH-118).
func validateChain(file string, c Chain) error {
	if !c.Stack {
		return nil
	}
	return fmt.Errorf("%w: %s: chain.stack: true is refused because fanin does not yet hold a stacked task's PR back "+
		"until its predecessor merged, end the relation of a cancelled, failed or rewritten predecessor, or sync and "+
		"land stacked branches; remove the key or set it to false", ErrChainStack, file)
}
