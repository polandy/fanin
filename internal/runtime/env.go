package runtime

import (
	"slices"
	"strings"
)

// ChildEnvAllow are the names a child process inherits from fanind's environment; a trailing * matches a prefix.
var ChildEnvAllow = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_*", "TZ", "TERM", "TMPDIR", "XDG_*",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "GIT_*",
}

// gitAskPass is the one GIT_* name a child never inherits: it can hand out credentials.
const gitAskPass = "GIT_ASKPASS"

// ChildEnv is the environment of a child process: the ChildEnvAllow names of base, then extra, without any name
// in secrets wherever it came from.
func ChildEnv(base, extra, secrets []string) []string {
	out := make([]string, 0, len(extra)+len(ChildEnvAllow))
	for _, kv := range base {
		if name, _, ok := strings.Cut(kv, "="); ok && allowed(name) {
			out = append(out, kv)
		}
	}
	out = append(out, extra...)
	return slices.DeleteFunc(out, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(secrets, name)
	})
}

func allowed(name string) bool {
	if name == gitAskPass {
		return false
	}
	for _, a := range ChildEnvAllow {
		if prefix, ok := strings.CutSuffix(a, "*"); (ok && strings.HasPrefix(name, prefix)) || a == name {
			return true
		}
	}
	return false
}

// Environ is the child environment of c: ChildEnv of base and c.Env, with the names of c.Secrets let through.
func (c Cmd) Environ(base, secrets []string) []string {
	strip := slices.DeleteFunc(slices.Clone(secrets), func(s string) bool { return slices.Contains(c.Secrets, s) })
	return ChildEnv(base, c.Env, strip)
}
