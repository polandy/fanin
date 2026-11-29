package sched

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/herdr"
)

// Limits of a shortened agent name (SCENARIOS SP-14).
const (
	// agentHashLen is how many hex digits of the full name's hash it keeps.
	agentHashLen = 8
	// maxAgentName is herdr's longest agent name.
	maxAgentName = 32
)

// agentNameOdd matches each run of characters herdr refuses in an agent name.
var agentNameOdd = regexp.MustCompile(`[^a-z0-9_-]+`)

// AgentName is the agent of the task's run number n; it carries no lane name (SCENARIOS LN-1). A name herdr
// would refuse is shortened to a valid prefix, a hash of the full name and n (SCENARIOS SP-14).
func AgentName(task model.TaskID, n int) string {
	full := fmt.Sprintf("%s-%d", task, n)
	if herdr.AgentNamePattern.MatchString(full) {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	tail := "-" + hex.EncodeToString(sum[:])[:agentHashLen] + "-" + strconv.Itoa(n)
	prefix := strings.Trim(agentNameOdd.ReplaceAllString(strings.ToLower(string(task)), "-"), "-")
	return prefix[:min(len(prefix), max(0, maxAgentName-len(tail)))] + tail
}
