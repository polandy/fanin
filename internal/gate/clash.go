package gate

import "github.com/polandy/fanin/internal/forge"

// CauseClash is a failed ClashContext status: the PR yields a path or series number to an earlier open PR
// (SCENARIOS CH-69).
const CauseClash Cause = "clash"

// ClashContext is the commit status the merge-time backstop posts on a PR head (SCENARIOS CH-37).
const ClashContext = "fanin/clash"

// ClashReason leads the reason of a CauseClash red; the status description follows.
const ClashReason = "clash: "

// newest is the later of the clash statuses cur and c; an Expected one is none.
func newest(cur, c *forge.Check) *forge.Check {
	if c.Expected || (cur != nil && !c.UpdatedAt.After(cur.UpdatedAt)) {
		return cur
	}
	return c
}

// clashHead is res with head set when its cause is a clash.
func clashHead(res Result, head string) Result {
	if res.Cause == CauseClash {
		res.Head = head
	}
	return res
}

// withClash adds the reason of a failed clash status to reasons: the cause when there is no other, else in also.
func withClash(cause Cause, reasons []string, clash *forge.Check) (Cause, []Cause, []string) {
	why := clashReason(clash)
	switch {
	case why == "":
		return cause, nil, reasons
	case len(reasons) == 0:
		return CauseClash, nil, []string{why}
	}
	return cause, []Cause{CauseClash}, append(reasons, why)
}

// clashReason is the reason of a failed clash status, or "" when there is none (SCENARIOS CH-69).
func clashReason(clash *forge.Check) string {
	if clash == nil || !failed(clash.State) {
		return ""
	}
	return ClashReason + clash.Description
}
