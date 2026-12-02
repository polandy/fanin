// Package version reports the fanin build version.
package version

import "runtime/debug"

// Version is set at build time with -ldflags -X.
var Version = "dev"

// Commit is the build's commit, set at build time with -ldflags -X; empty falls back to the VCS stamp of go build.
var Commit = ""

// CommitUnknown is the commit of a build that carries neither a stamp nor VCS data.
const CommitUnknown = "unknown"

// commitLen is how many characters of a VCS revision CommitID keeps.
const commitLen = 12

// String returns the version line both binaries print.
func String(binary string) string {
	return binary + " " + Version
}

// CommitID is the commit the binary was built from, never empty.
func CommitID() string {
	if Commit != "" {
		return Commit
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value[:min(commitLen, len(s.Value))]
			}
		}
	}
	return CommitUnknown
}
