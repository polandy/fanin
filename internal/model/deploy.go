package model

// DeployWait is what a self-deploy waits on (SCENARIOS DP-9).
type DeployWait string

// The self-deploy waits.
const (
	WaitNone      DeployWait = "none"
	WaitMerge     DeployWait = "merge"
	WaitPostMerge DeployWait = "post_merge"
	WaitActivity  DeployWait = "activity"
	WaitSpawn     DeployWait = "spawn"
	// WaitBuild is a drain with nothing in flight: the deploy builds and restarts.
	WaitBuild DeployWait = "build"
	WaitRetry DeployWait = "retry"
	// WaitInterval is a merge held back by self_deploy.min_interval.
	WaitInterval DeployWait = "interval"
)

// AllDeployWaits lists every DeployWait.
var AllDeployWaits = []DeployWait{WaitNone, WaitMerge, WaitPostMerge, WaitActivity, WaitSpawn, WaitBuild, WaitRetry, WaitInterval}

// DeployFailure says why a self-deploy failed (SCENARIOS DP-10, DP-11).
type DeployFailure string

// The self-deploy failures.
const (
	// FailCommand is a deploy command that failed to run.
	FailCommand DeployFailure = "command"
	// FailNotRestarted is a deploy that ended or stayed blocked without restarting fanind.
	FailNotRestarted DeployFailure = "not_restarted"
)
