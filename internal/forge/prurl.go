package forge

// GitHubURL is the web base of github.com, used when a GitHub forge names no URL of its own.
const GitHubURL = "https://github.com"

// PRURL is the web link of PR pr in repo on a forge of kind at base; empty when any part is missing or the kind
// is unknown (SCENARIOS UI-11).
func PRURL(kind Kind, base, repo string, pr int) string { return NewLinks(kind, base, repo).PR(pr) }
