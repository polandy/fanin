// Package doctor checks that every component fanin depends on answers: config, store, herdr, forge auth, branch
// protection and systemd. A component that does not answer is a failed row, never an ok one.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/store"
)

// Status is the verdict of one row.
type Status string

// The row verdicts. Skip is a check that cannot run here and says why; it is not a pass.
const (
	OK   Status = "ok"
	Fail Status = "FAIL"
	Skip Status = "skip"
	// Warn is a finding that does not fail the run.
	Warn Status = "warn"
)

// The checks, by name.
const (
	CheckConfig = "config"
	CheckStore  = "store"
	// CheckStoreEvents names the database size and the events of the last hour per type (OB-26).
	CheckStoreEvents = "store-events"
	// CheckStoreBackups lists the pre-migration backup files and their total size (SQ-11).
	CheckStoreBackups = "store-backups"
	CheckHerdr        = "herdr"
	CheckForgeAuth    = "forge-auth"
	CheckProtection   = "branch-protection"
	CheckSystemd      = "systemd"
	// CheckModels checks the picker, worker and reviewer model of a project against their runtimes (RL-2).
	CheckModels = "models"
	// CheckReviewImage checks that the reviewer of a project with a render check takes images (RL-3).
	CheckReviewImage = "review-image"
	// CheckHC checks hc's version and machines for a project on worker_runtime hc (HC-18).
	CheckHC = "hc"
	// CheckDaemonPath checks that fanind's tools resolve on the PATH of the fanind unit, not the shell's (HC-18).
	CheckDaemonPath = "daemon-path"
	// CheckJobTimeouts warns about workflow jobs without a timeout-minutes (GH-22).
	CheckJobTimeouts = "job-timeouts"
	// CheckVerifySkill checks that a project's verify skill dir is on the base branch (VF-5).
	CheckVerifySkill = "verify-skill"
	// CheckFeatureMap warns about a feature file that matches no file of the repo and fails an unreadable map (VF-44).
	CheckFeatureMap = "feature-map"
	// CheckVerifyHost checks that a project's verify host is local with a checkout (VF-6).
	CheckVerifyHost = "verify-host"
	// CheckPreGoHost checks that a project's pre_go_check_host answers over ssh (GT-13).
	CheckPreGoHost = "pre-go-host"
	// CheckNotify checks the ntfy owner notifier; unconfigured it is skipped as off (OA-39).
	CheckNotify = "notify"
	// CheckQueueToken checks that the variable queue_token_env names is set; unconfigured it is skipped as off.
	CheckQueueToken = "queue-token"
)

// Unit is the systemd unit of the daemon.
const Unit = "fanind"

// activeState is what systemctl is-active prints for a running unit.
const activeState = "active"

// CallTimeout bounds every external call.
const CallTimeout = 20 * time.Second

// Deps is what Run needs.
type Deps struct {
	ConfigDir string
	Getenv    func(string) string
	// ReadFile reads a forge's token_file; nil means os.ReadFile.
	ReadFile func(string) ([]byte, error)
	Runner   runtime.Runner
	// FindInPath resolves a program in the dirs of a PATH value; nil means the executables on disk.
	FindInPath func(name, path string) (string, error)
	// Cgroups reads /proc/<pid>/cgroup; nil means the real /proc.
	Cgroups CgroupReader
}

// Result is one row of the table.
type Result struct {
	Check   string
	Subject string
	Status  Status
	Detail  string
}

// Failed counts the failed rows.
func Failed(res []Result) int {
	n := 0
	for _, r := range res {
		if r.Status == Fail {
			n++
		}
	}
	return n
}

type doctor struct {
	Deps
	cfg     config.Config
	secrets []string
	res     []Result
	// unitPath is the PATH of the fanind unit; unitPathErr says why it is unknown.
	unitPath    string
	unitPathErr error
}

// Run checks every component. An invalid config fails its row and every row that depends on it.
func Run(ctx context.Context, d Deps) []Result {
	dr := &doctor{Deps: d}
	cfg, err := config.Load(d.ConfigDir)
	if err != nil {
		dr.add(CheckConfig, "", err)
		dr.add(CheckStore, "", errors.New("not checked: the config is invalid; fix it first"))
		dr.add(CheckHerdr, "", errors.New("not checked: the config is invalid; fix it first"))
		dr.add(CheckSystemd, "", errors.New("not checked: the config is invalid; fix it first"))
		return dr.res
	}
	dr.cfg = cfg
	dr.add(CheckConfig, "", nil, "valid, "+fmt.Sprint(len(cfg.Projects))+" projects")
	for _, f := range cfg.Forges {
		if v, _ := d.forgeToken(f); v != "" {
			dr.secrets = append(dr.secrets, v)
		}
	}
	if v := d.Getenv(cfg.OwnerTokenEnv); v != "" {
		dr.secrets = append(dr.secrets, v)
	}
	if v := d.Getenv(cfg.QueueTokenEnv); cfg.QueueTokenEnv != "" && v != "" {
		dr.secrets = append(dr.secrets, v)
	}
	if v := d.Getenv(cfg.Notify.NtfyTokenEnv); cfg.Notify.NtfyTokenEnv != "" && v != "" {
		dr.secrets = append(dr.secrets, v)
	}
	dr.store()
	dr.notify()
	dr.queueToken()
	dr.herdr(ctx)
	dr.daemonPath(ctx)
	dr.serviceCgroup(ctx)
	for _, p := range cfg.Projects {
		dr.forgeAuth(ctx, p)
		dr.tokenScope(ctx, p)
		dr.protection(ctx, p)
		dr.models(ctx, p)
		dr.hc(ctx, p)
		dr.jobTimeouts(p)
		dr.verifyRun(ctx, p)
		dr.preGoHost(ctx, p)
	}
	dr.systemd(ctx)
	return dr.res
}

// add records a row: a nil err is ok with the first detail, an error fails with its scrubbed text.
func (d *doctor) add(check, subject string, err error, detail ...string) {
	r := Result{Check: check, Subject: subject, Status: OK, Detail: strings.Join(detail, " ")}
	if err != nil {
		r.Status, r.Detail = Fail, d.scrub(err.Error())
	}
	d.res = append(d.res, r)
}

// warn records a row that passes the run but names something to fix.
func (d *doctor) warn(check, subject, detail string) {
	d.res = append(d.res, Result{Check: check, Subject: subject, Status: Warn, Detail: d.scrub(detail)})
}

func (d *doctor) skip(check, subject, why string) {
	d.res = append(d.res, Result{Check: check, Subject: subject, Status: Skip, Detail: why})
}

// scrub removes every known token value and anything that looks like a credential.
func (d *doctor) scrub(s string) string {
	for _, v := range d.secrets {
		s = strings.ReplaceAll(s, v, forge.Redacted)
	}
	return forge.Redact(s)
}

func (d *doctor) store() {
	path := d.cfg.Store
	if _, err := os.Stat(path); err != nil {
		d.add(CheckStore, "", fmt.Errorf("no store file at %s: %w; start fanind once or fix store in fanin.yaml", path, err))
		return
	}
	st, err := store.Open(context.Background(), path, clock.Real{}, store.WithTailKeeper(runtail.Keeper(runtail.RunsDir(path))))
	if err != nil {
		d.add(CheckStore, "", fmt.Errorf("open %s: %w", path, err))
		return
	}
	events, arch := d.storeEvents(st, path), d.storeArchive(st, path)
	if err := st.Close(); err != nil {
		d.add(CheckStore, "", fmt.Errorf("close %s: %w", path, err))
		return
	}
	d.add(CheckStore, "", nil, path)
	d.res = append(d.res, events, d.storeBackups(path), arch)
}

func (d *doctor) herdr(ctx context.Context) {
	uses := false
	for _, k := range d.cfg.WorkerKinds {
		uses = uses || k.Runtime == config.RuntimeHerdr
	}
	if !uses {
		d.skip(CheckHerdr, "", "no worker kind runs in herdr")
		return
	}
	_, err := d.run(ctx, nil, herdr.Program, "workspace", "list")
	d.add(CheckHerdr, "", err, "answers")
}

func (d *doctor) systemd(ctx context.Context) {
	out, err := d.run(ctx, nil, "systemctl", "is-active", Unit)
	state := strings.TrimSpace(string(out))
	switch {
	case err != nil && state != "":
		d.add(CheckSystemd, Unit, fmt.Errorf("unit %s is %s; start it with: sudo systemctl start %s", Unit, state, Unit))
	case err != nil:
		d.add(CheckSystemd, Unit, err)
	case state != activeState:
		d.add(CheckSystemd, Unit, fmt.Errorf("unit %s is %q, want %s; start it with: sudo systemctl start %s",
			Unit, state, activeState, Unit))
	default:
		d.add(CheckSystemd, Unit, nil, activeState)
	}
}

func (d *doctor) forgeAuth(ctx context.Context, p config.Project) {
	f := d.cfg.Forges[p.Forge]
	var err error
	switch f.Kind {
	case config.ForgeGitHub:
		_, err = d.gh(ctx, f, "auth", "status")
		if v, _ := d.forgeToken(f); v == "" {
			d.ghFallback(p, f, err)
			return
		}
	case config.ForgeGitea:
		_, err = d.gitea(ctx, f, "/api/v1/user")
	default:
		err = fmt.Errorf("forge %q has kind %q; use github or gitea", p.Forge, f.Kind)
	}
	d.add(CheckForgeAuth, p.Name, err, p.Forge+" accepts the token")
}

// protection checks that the base branch requires the fanin/review status.
func (d *doctor) protection(ctx context.Context, p config.Project) {
	if p.Host != config.HostLocal {
		d.skip(CheckProtection, p.Name, "repo lives on host "+p.Host+"; run fanin doctor there")
		return
	}
	f := d.cfg.Forges[p.Forge]
	repo, err := d.repo(ctx, p)
	if err != nil {
		d.add(CheckProtection, p.Name, err)
		return
	}
	var contexts []string
	switch f.Kind {
	case config.ForgeGitHub:
		contexts, err = d.githubContexts(ctx, f, repo, p.Base)
	case config.ForgeGitea:
		contexts, err = d.giteaContexts(ctx, f, repo, p.Base)
	default:
		err = fmt.Errorf("forge %q has kind %q; use github or gitea", p.Forge, f.Kind)
	}
	switch {
	case err != nil:
		d.add(CheckProtection, p.Name, err)
	case !slices.Contains(contexts, gate.ReviewContext):
		d.add(CheckProtection, p.Name, fmt.Errorf("%s on %s requires %v but not %q; add it to the branch protection rule",
			p.Base, repo, contexts, gate.ReviewContext))
	default:
		d.add(CheckProtection, p.Name, nil, repo+"@"+p.Base+" requires "+gate.ReviewContext)
	}
}

func (d *doctor) githubContexts(ctx context.Context, f config.Forge, repo, base string) ([]string, error) {
	out, err := d.gh(ctx, f, "api", "repos/"+repo+"/branches/"+base+"/protection/required_status_checks",
		"--jq", ".contexts")
	if err != nil {
		return nil, fmt.Errorf("read the branch protection of %s@%s: %w", repo, base, err)
	}
	var contexts []string
	if err := json.Unmarshal(out, &contexts); err != nil {
		return nil, fmt.Errorf("branch protection of %s@%s: unreadable answer: %w", repo, base, err)
	}
	return contexts, nil
}

func (d *doctor) giteaContexts(ctx context.Context, f config.Forge, repo, base string) ([]string, error) {
	out, err := d.gitea(ctx, f, "/api/v1/repos/"+repo+"/branch_protections/"+base)
	if err != nil {
		return nil, fmt.Errorf("read the branch protection of %s@%s: %w", repo, base, err)
	}
	var body struct {
		Contexts []string `json:"status_check_contexts"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		return nil, fmt.Errorf("branch protection of %s@%s: unreadable answer: %w", repo, base, err)
	}
	return body.Contexts, nil
}

// gitea GETs path with the forge token; curl reads its config, token included, from stdin so it stays out of argv.
func (d *doctor) gitea(ctx context.Context, f config.Forge, path string) ([]byte, error) {
	token, err := d.forgeToken(f)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, fmt.Errorf("$%s is empty; export the forge token there (token_env in forges.yaml)", f.TokenEnv)
	}
	base := strings.TrimSuffix(f.URL, "/")
	cfg := fmt.Sprintf("url = %q\nheader = %q\n", base+path, "Authorization: token "+token)
	return d.run(ctx, []byte(cfg), "curl", "-fsS", "-K", "-")
}

// repo reads owner/name from the origin remote of the project's checkout.
func (d *doctor) repo(ctx context.Context, p config.Project) (string, error) {
	out, err := d.run(ctx, nil, "git", "-C", p.Path, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("read the origin of %s: %w", p.Path, err)
	}
	return ParseRepo(strings.TrimSpace(string(out)))
}

// ParseRepo returns owner/name from a git remote URL, ssh or http(s).
func ParseRepo(remote string) (string, error) {
	path := remote
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		path = u.Path
	} else if _, after, ok := strings.Cut(remote, ":"); ok {
		path = after
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(path, ".git"), "/"), "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[len(parts)-2] == "" {
		return "", fmt.Errorf("remote %q has no owner/name; set origin to the forge URL of the repo", forge.Redact(remote))
	}
	return strings.Join(parts[len(parts)-2:], "/"), nil
}

// gh runs gh with the forge's token as GH_TOKEN, the one variable the runner's allowlist lets through; an unset
// token_env leaves gh on its own login.
func (d *doctor) gh(ctx context.Context, f config.Forge, args ...string) ([]byte, error) {
	token, _ := d.forgeToken(f) // unreadable: gh stays on its own login and the auth check reports it
	cmd := github.Authed(runtime.Cmd{Argv: append([]string{github.Program}, args...), Timeout: CallTimeout},
		forge.NewSecret(token))
	res, err := d.Runner.Run(ctx, cmd)
	if err != nil {
		return res.Stdout, fmt.Errorf("%s: %w", github.Program, err)
	}
	return res.Stdout, nil
}

// ghFallback records the forge-auth row of a forge whose token_env is unset: gh used its own login.
func (d *doctor) ghFallback(p config.Project, f config.Forge, err error) {
	note := fmt.Sprintf("$%s is unset; gh falls back to its own login, not the token fanind uses", f.TokenEnv)
	if err != nil {
		d.add(CheckForgeAuth, p.Name, fmt.Errorf("%w (%s)", err, note))
		return
	}
	d.warn(CheckForgeAuth, p.Name, p.Forge+" accepts gh's login, but "+note)
}

func (d *doctor) run(ctx context.Context, stdin []byte, argv ...string) ([]byte, error) {
	res, err := d.Runner.Run(ctx, runtime.Cmd{Argv: argv, Stdin: stdin, Timeout: CallTimeout})
	if err != nil {
		return res.Stdout, fmt.Errorf("%s: %w", argv[0], err)
	}
	return res.Stdout, nil
}

// forgeToken is the forge's token from token_file or token_env.
func (d Deps) forgeToken(f config.Forge) (string, error) {
	if d.ReadFile == nil {
		return f.Token(d.Getenv, os.ReadFile)
	}
	return f.Token(d.Getenv, d.ReadFile)
}
