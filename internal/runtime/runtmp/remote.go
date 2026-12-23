package runtmp

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// oddExit is the exit code of the scripts for a path that is no directory of the ssh user.
const oddExit = 45

// scriptHead names the root r and defines own, which refuses anything but a directory of the ssh user.
const scriptHead = `umask 077; r=` + RemoteBase + `/` + RootPrefix + `$(id -u)
own() { [ ! -L "$1" ] && [ -d "$1" ] && [ -O "$1" ] || { echo "$1 is no directory of this user" >&2; exit 45; }; }
`

// MakeScript creates the root, the directory $1 below it and, when $2 is set, $2 below that, and prints the last.
const MakeScript = scriptHead + `d="$r/$1"
for p in "$r" "$d" "$d/$2"; do
  [ -e "$p" ] || [ -L "$p" ] || mkdir "$p" || [ -d "$p" ] || exit 1
  own "$p"; chmod 700 "$p" || exit 1
done
printf %s "$d${2:+/$2}"`

// ListScript prints the root, then "<kind> <name>" per entry, each ended by a NUL; no root prints nothing.
const ListScript = scriptHead + `[ -e "$r" ] || [ -L "$r" ] || exit 0
own "$r"; printf '%s\0' "$r"
for p in "$r"/* "$r"/.[!.]*; do
  if [ -L "$p" ]; then k=symlink; elif [ ! -e "$p" ]; then continue; elif [ ! -d "$p" ]; then k=file
  elif [ ! -O "$p" ]; then k=foreign; else k=dir; fi
  printf '%s %s\0' "$k" "${p##*/}"
done`

// RemoveScript deletes the directory $1 below the root, read-only directories in it included.
const RemoveScript = scriptHead + `d="$r/$1"
[ -e "$d" ] || [ -L "$d" ] || exit 0
own "$r"; own "$d"
rm -rf -- "$d" 2>/dev/null && exit 0
chmod -R u+rwX -- "$d"; rm -rf -- "$d"`

// oddKinds maps the kinds ListScript prints to an entry's oddness.
var oddKinds = map[string]string{"dir": "", "symlink": oddSymlink, "file": oddFile, "foreign": oddForeign}

// script runs a script on host with args as $1 and on.
func (d Dirs) script(ctx context.Context, host, text string, args ...string) (string, error) {
	if d.Hosts == nil {
		return "", fmt.Errorf("%w %q", ErrNoHost, host)
	}
	r, err := d.Hosts(host)
	if err != nil {
		return "", fmt.Errorf("%w %q: %w", ErrNoHost, host, err)
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{"sh", "-c", text, "sh"}, args...), Timeout: runtime.ToolTimeout})
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code == oddExit {
		return "", fmt.Errorf("%w on host %s: %s", ErrNotRunDir, host, exit.StderrTail)
	}
	if err != nil {
		return "", fmt.Errorf("on host %s: %w", host, err)
	}
	return string(res.Stdout), nil
}

// remotePath names the directory of run in messages; only the host knows its uid.
func remotePath(run model.RunID) string {
	return path.Join(RemoteBase, RootPrefix+"<uid>", string(run))
}

func (d Dirs) makeRemote(ctx context.Context, host string, run model.RunID, sub string) (string, error) {
	out, err := d.script(ctx, host, MakeScript, string(run), sub)
	if err != nil {
		return "", fmt.Errorf("runtmp: make the temp directory %s: %w", remotePath(run), err)
	}
	if !path.IsAbs(out) || path.Base(strings.TrimSuffix(out, "/"+sub)) != string(run) {
		return "", fmt.Errorf("runtmp: make the temp directory %s on host %s: %w: %q", remotePath(run), host, runtime.ErrOddAnswer, out)
	}
	return out, nil
}

func (d Dirs) listRemote(ctx context.Context, host string) ([]Entry, error) {
	out, err := d.script(ctx, host, ListScript)
	if err != nil {
		return nil, fmt.Errorf("runtmp: list the run directories: %w", err)
	}
	if out == "" {
		return nil, nil
	}
	root, rest, _ := strings.Cut(out, "\x00")
	var ents []Entry
	for line := range strings.SplitSeq(strings.TrimSuffix(rest, "\x00"), "\x00") {
		if line == "" {
			continue
		}
		kind, name, _ := strings.Cut(line, " ")
		odd, ok := oddKinds[kind]
		if !ok {
			return nil, fmt.Errorf("runtmp: list %s on host %s: %w: %q", root, host, runtime.ErrOddAnswer, line)
		}
		ents = append(ents, entry(root, name, odd))
	}
	return ents, nil
}

func (d Dirs) removeRemote(ctx context.Context, host string, run model.RunID) error {
	if _, err := d.script(ctx, host, RemoveScript, string(run)); err != nil {
		return fmt.Errorf("runtmp: remove %s: %w", remotePath(run), err)
	}
	return nil
}
