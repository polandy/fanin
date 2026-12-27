package runtime

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrEndpointKey is returned when the key file of an endpoint is missing, unreadable or empty (SCENARIOS MC-24).
var ErrEndpointKey = errors.New("runtime: endpoint key unusable")

// ErrEndpointConfig is returned when the endpoint's config directory brings credentials or a server of its own, or
// cannot be checked (SCENARIOS MC-21).
var ErrEndpointConfig = errors.New("runtime: endpoint config directory unusable")

// The variables that point Claude Code at an endpoint (SCENARIOS MC-18).
const (
	EnvBaseURL   = "ANTHROPIC_BASE_URL"
	EnvAuthToken = "ANTHROPIC_AUTH_TOKEN"
	EnvConfigDir = "CLAUDE_CONFIG_DIR"
	// EnvAttribution set to 0 drops the per-request line in the system prompt that defeats a server's prefix cache.
	EnvAttribution = "CLAUDE_CODE_ATTRIBUTION_HEADER"
	// EnvEndpointKeyFile tells the wrapper where the key is; claude does not get it.
	EnvEndpointKeyFile = "FANIN_ENDPOINT_KEY_FILE"
)

// endpointModelVars name the main, small and subagent model, and what each Claude alias stands for.
const endpointModelVars = "ANTHROPIC_MODEL ANTHROPIC_DEFAULT_HAIKU_MODEL ANTHROPIC_DEFAULT_SONNET_MODEL " +
	"ANTHROPIC_DEFAULT_OPUS_MODEL ANTHROPIC_DEFAULT_FABLE_MODEL CLAUDE_CODE_SUBAGENT_MODEL"

// NoEndpointKey is the token sent to a server without a key, so claude asks for no login.
const NoEndpointKey = "fanin-no-key"

// The permission modes of a Claude worker (docs/dev/adr/0019-workers-in-permission-mode-auto.md).
const (
	permissionAuto = "auto"
	// PermissionDefault is the mode of every run against an endpoint, headless ones included.
	PermissionDefault = "default"
)

// The variables a run against an endpoint takes from nobody: prefixes, and the owner's logins.
const (
	ownerPrefixes = "ANTHROPIC_|CLAUDE_CODE_USE_|CLAUDE_CODE_EXTRA_"
	ownerLogins   = "CLAUDE_CODE_OAUTH_TOKEN CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR"
)

const (
	// userConfigFiles are what claude reads in CLAUDE_CONFIG_DIR whatever --setting-sources says.
	userConfigFiles = "settings.json .claude.json .config.json"
	// ownerKeyPattern matches a JSON key with one of these names or with a \u escape; grep -E and Go read it alike.
	ownerKeyPattern = `"(apiKeyHelper|primaryApiKey|CLAUDE_CODE_OAUTH_TOKEN[A-Z_]*|CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR|(` +
		ownerPrefixes + `)[A-Za-z0-9_]*|[^"]*\\u[^"]*)"[[:space:]]*:`
	ownerKeyFix = "sets apiKeyHelper, primaryApiKey (a Console login) or a login, ANTHROPIC_, CLAUDE_CODE_USE_ or " +
		"CLAUDE_CODE_EXTRA_ variable " +
		"(or a name with a unicode escape); remove it, the endpoint block sets server and key"
)

var ownerKey = regexp.MustCompile(ownerKeyPattern)

// endpointScript drops what the run inherited for the owner's account, by prefix since a new claude adds names, and
// refuses a config directory that brings it back; then it reads the key file, exports the token and execs its arguments
// without the settings files of the repository.
const endpointScript = `v=$(env | sed -nE 's/^((` + ownerPrefixes + `)[A-Za-z0-9_]*)=.*/\1/p')
[ -n "$v" ] || { echo "fanin: cannot list the environment; put env and sed on PATH" >&2; exit 1; }
for n in $v; do
  case " ` + EnvBaseURL + ` ` + endpointModelVars + ` " in *" $n "*) ;; *) unset "$n" ;; esac
done
unset s t ` + ownerLogins + `
for s in ` + userConfigFiles + `; do
  s=$` + EnvConfigDir + `/$s
  [ -e "$s" ] || continue
  t=$(tr '\n\r\t' '   ' <"$s") || { echo "fanin: cannot read $s; make it readable and put tr on PATH" >&2; exit 1; }
  printf '%s' "$t" | LC_ALL=C grep -E '` + ownerKeyPattern + `' >/dev/null
  case $? in
    1) ;;
    0) echo "fanin: $s ` + ownerKeyFix + `" >&2; exit 1 ;;
    *) echo "fanin: cannot check $s; put grep on PATH" >&2; exit 1 ;;
  esac
done
f=$` + EnvEndpointKeyFile + ` k=` + NoEndpointKey + `
fail() { echo "fanin: endpoint key file $f is $1; fix endpoint.key_file" >&2; exit 1; }
if [ -n "$f" ]; then
  k=
  [ -f "$f" ] && [ -r "$f" ] || fail "missing or unreadable"
  read -r k <"$f" || :
  k=${k%"$(printf '\r')"}
  case $k in *[0-9A-Za-z]*) ;; *) fail "empty or holds no key" ;; esac
fi
unset ` + EnvEndpointKeyFile + `
export ` + EnvAuthToken + `="$k"
c=$1; shift
exec "$c" --setting-sources user "$@"
`

// EndpointShim is an executable named claude that runs the next claude on PATH through the wrapper.
const EndpointShim = `#!/bin/sh
d=${0%/*} p=
set -f; IFS=:
for e in $PATH; do [ "$e" = "$d" ] || p=$p:$e; done
unset IFS; set +f
PATH=${p#:}; export PATH
set -- ` + KindClaude + ` "$@"
` + endpointScript

// Endpoint is the Anthropic-compatible server a run talks to; a nil Endpoint is the owner's own Claude account.
type Endpoint struct {
	BaseURL string
	// Model is the endpoint's model id.
	Model string
	// ConfigDir and KeyFile are paths on the run's host; an empty KeyFile is a server without a key.
	ConfigDir string
	KeyFile   string
	// Host is the worker host that serves the endpoint; empty for this host or any.
	Host string
}

// Ready refuses an incomplete endpoint and, for a run on this host, one of another host, a config directory
// with credentials of its own or an unusable key file (SCENARIOS MC-24, MC-21).
func (e *Endpoint) Ready(local bool) error {
	if e == nil {
		return nil
	}
	for _, f := range []struct{ key, value string }{
		{"BaseURL", e.BaseURL}, {"ConfigDir", e.ConfigDir},
	} {
		if f.value == "" {
			return fmt.Errorf("%w: Endpoint.%s is empty; set it in the endpoint block of the worker kind", ErrInvalidSpec, f.key)
		}
	}
	if e.Model == "" {
		return fmt.Errorf("%w: Endpoint.Model is empty; name the run's model alias under endpoint.models of the worker kind",
			ErrInvalidSpec)
	}
	if local && e.Host != "" {
		return fmt.Errorf("%w: the endpoint is served on host %s and this run starts on the control host; "+
			"use a worker kind whose endpoint.host is local or unset", ErrInvalidSpec, e.Host)
	}
	if !local {
		return nil
	}
	if err := checkConfigDir(e.ConfigDir); err != nil {
		return err
	}
	if e.KeyFile == "" {
		return nil
	}
	return checkKeyFile(e.KeyFile)
}

// checkConfigDir refuses what the wrapper does: a user-level file that brings credentials or a server.
func checkConfigDir(dir string) error {
	for _, name := range strings.Fields(userConfigFiles) {
		file := filepath.Join(dir, name)
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: cannot check %s: %w; make it a readable file", ErrEndpointConfig, file, err)
		}
		if ownerKey.Match(data) {
			return fmt.Errorf("%w: %s %s", ErrEndpointConfig, file, ownerKeyFix)
		}
	}
	return nil
}

// checkKeyFile accepts what the wrapper does: a first line with an ASCII letter or digit.
func checkKeyFile(path string) error {
	bad := func(what any) error {
		return fmt.Errorf("%w: key file %s: %v; write the key on its first line or fix endpoint.key_file",
			ErrEndpointKey, path, what)
	}
	info, err := os.Stat(path)
	if err != nil {
		return bad(err)
	}
	if !info.Mode().IsRegular() {
		return bad("not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return bad(err)
	}
	if first, _, _ := strings.Cut(string(data), "\n"); !strings.ContainsFunc(first, alphanumeric) {
		return bad("it is empty or holds no key")
	}
	return nil
}

func alphanumeric(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
}

// Env is what the run's process gets besides its token; it holds the key file's path, never the key.
func (e *Endpoint) Env() []string {
	if e == nil {
		return nil
	}
	env := []string{EnvBaseURL + "=" + e.BaseURL, EnvConfigDir + "=" + e.ConfigDir, EnvAttribution + "=0",
		EnvEndpointKeyFile + "=" + e.KeyFile}
	for _, name := range strings.Fields(endpointModelVars) {
		env = append(env, name+"="+e.Model)
	}
	return env
}

// Wrap is argv behind the wrapper that reads the key file at each start; it needs Env in its environment.
func (e *Endpoint) Wrap(argv []string) []string {
	if e == nil {
		return argv
	}
	return append([]string{"sh", "-c", endpointScript, "fanin-endpoint"}, argv...)
}

// ModelArg is the --model of the run: the endpoint's id for an endpoint kind, else Model.
func (s RunSpec) ModelArg() string {
	if s.Endpoint != nil {
		return s.Endpoint.Model
	}
	return s.Model
}

// PermissionMode is the --permission-mode of the run; a run against an endpoint never gets auto (SCENARIOS MC-18).
func (s RunSpec) PermissionMode() string {
	if s.Endpoint != nil {
		return PermissionDefault
	}
	return permissionAuto
}

// SkillArgs hands SkillDir to claude; an endpoint run needs it as a plugin too, since --setting-sources user hides the
// skills of an --add-dir directory (SCENARIOS MC-22).
func (s RunSpec) SkillArgs() []string {
	switch {
	case s.SkillDir == "":
		return nil
	case s.Endpoint == nil:
		return []string{"--add-dir", s.SkillDir}
	}
	return []string{"--add-dir", s.SkillDir, "--plugin-dir", path.Join(s.SkillDir, ".claude")}
}
