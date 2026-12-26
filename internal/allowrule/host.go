package allowrule

import (
	"context"
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/runtime"
)

// OnHost is a remote worker host reached through its runner.
func OnHost(r runtime.Runner) Host { return Host{Resolve: HostResolve(r), List: HostList(r)} }

// listScript prints every entry below $1, find's errors included, a "link" line for each symlink to a directory or
// one that does not resolve and a "symlink" line for every other symlink, then the end mark $3 only when both finds
// succeeded, at most $2 lines; a find killed or cut short by head prints no end mark.
const listScript = `cd -P -- "$1" || exit 1; { find . -mindepth 1 2>&1 && ` +
	`find . -mindepth 1 -type l -exec sh -c 'for l do if [ -d "$l" ] || [ ! -e "$l" ]; then ` +
	`printf "link %s\n" "$l"; else printf "symlink %s\n" "$l"; fi; done' sh {} + 2>&1 && printf '%s\n' "$3"; } | ` +
	`head -n "$2"`

// symlinkLine starts the listing line of a symlink that names a file.
const symlinkLine = "symlink ./"

// listEnd starts the end mark; a fresh random tail per listing keeps a file name from forging it.
const listEnd = "fanin-list-end-"

// HostList lists a directory on a remote worker host through its runner; a line that is no entry, or an answer
// without the end mark as its last line, is an error.
func HostList(r runtime.Runner) List {
	return func(ctx context.Context, dir string, limit int) (Listing, error) {
		mark := listEnd + rand.Text()
		res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", listScript, "sh", dir, strconv.Itoa(limit + 2), mark},
			Timeout: runtime.ToolTimeout})
		if err != nil {
			return Listing{}, fmt.Errorf("%w %s on the worker host: %w", ErrList, dir, err)
		}
		body, ok := strings.CutSuffix(string(res.Stdout), mark+"\n")
		if !ok || body != "" && !strings.HasSuffix(body, "\n") {
			return Listing{}, fmt.Errorf("%w %s: the worker host answered no end mark, so find did not finish", ErrList, dir)
		}
		var out Listing
		if body == "" {
			return out, nil
		}
		for _, l := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
			if strings.HasPrefix(l, symlinkLine) {
				out.Link = true
				continue
			}
			e, ok := strings.CutPrefix(l, "./")
			if !ok {
				return Listing{}, fmt.Errorf("%w %s: the worker host answered %q", ErrList, dir, l)
			}
			out.Entries = append(out.Entries, e)
		}
		if len(out.Entries) > limit {
			return Listing{}, fmt.Errorf("%w %s: the worker host answered more than %d entries", ErrList, dir, limit)
		}
		if err := asciiNames(dir, out.Entries); err != nil {
			return Listing{}, err
		}
		return out, nil
	}
}

// resolveScript prints, per argument, the real path of the directory it names, "symlink" for a symlink to a file or
// an empty line, and fails on a symlink that does not resolve. The x after pwd keeps a trailing newline of the name,
// which then makes the answer a line too long.
const resolveScript = `for p do if [ -n "$p" ] && [ -d "$p" ]; then ` +
	`d=$(cd -P -- "$p" && pwd -P && echo x) || exit 1; d=${d%?x}; printf '%s\n' "$d"; ` +
	`elif [ -n "$p" ] && [ -L "$p" ]; then [ -e "$p" ] || exit 1; printf 'symlink\n'; ` +
	`else printf '\n'; fi; done`

// HostResolve resolves paths on a remote worker host through its runner; no answer, or a short one, is an error.
func HostResolve(r runtime.Runner) Resolve {
	return func(ctx context.Context, paths []string) ([]string, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{"sh", "-c", resolveScript, "sh"}, paths...),
			Timeout: runtime.ToolTimeout})
		if err != nil {
			return nil, fmt.Errorf("%w on the worker host: %w", ErrResolve, err)
		}
		out, ok := strings.CutSuffix(string(res.Stdout), "\n")
		lines := strings.Split(out, "\n")
		if !ok || len(lines) != len(paths) {
			return nil, fmt.Errorf("%w: the worker host answered %d lines for %d paths", ErrResolve, len(lines), len(paths))
		}
		for _, l := range lines {
			if l != "" && l != LinkAnswer && !filepath.IsAbs(l) {
				return nil, fmt.Errorf("%w: the worker host answered %q, no absolute path", ErrResolve, l)
			}
		}
		return lines, nil
	}
}
