package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/internal/model"
)

// The files of the config directory.
const (
	fileFanin       = "fanin.yaml"
	fileHosts       = "hosts.yaml"
	fileForges      = "forges.yaml"
	fileWorkerKinds = "worker-kinds.yaml"
	fileTriggers    = "triggers.yaml"
	dirProjects     = "projects"
	extYAML         = ".yaml"
	extYML          = ".yml"
	// keyDefaults holds the project settings defaults in fanin.yaml.
	keyDefaults = "defaults"
	// keyReviewChecks holds a project's review checks, whose entries get their defaults from the schema.
	keyReviewChecks = "review_checks"
	// keyVerifyRun holds a project's opt-in verify run, whose block gets its defaults from the schema.
	keyVerifyRun = "verify_run"
	// keyQuality holds a project's quality block, which gets its defaults from the schema.
	keyQuality = "quality"
)

// rootSchemas maps each root file to its schema; only fanin.yaml is required.
var rootSchemas = map[string]string{
	fileFanin: schemaFanin, fileHosts: schemaHosts, fileForges: schemaForges, fileWorkerKinds: schemaWorkerKinds,
	fileTriggers: schemaTriggers,
}

// Rule names of the checks beyond the schema.
const (
	ruleFileKnown = "file-known"
	ruleHostKnown = "host-known"
	// ruleHostObserve is a project pinned to an observe-only host.
	ruleHostObserve = "host-observe-only"
	// ruleLanes is a lanes setting serial_parallel lanes cannot run (SCENARIOS CH-67).
	ruleLanes = "lanes"
	// The remote worker host rules (RH-5, RH-6).
	ruleRemoteHostKeys      = "remote-host-keys"
	ruleRemoteHostRuntime   = "remote-host-runtime"
	ruleRemoteHostKind      = "remote-host-kind"
	ruleRemoteHostVerifyRun = "remote-host-verify-run"
	ruleTunnelPort          = "tunnel-port-unique"
	ruleMirrorDir           = "mirror-dir"
	// ruleLoopRemote is a loop: fanin project on a host that is not local.
	ruleLoopRemote = "loop-fanin-local-host"
	// ruleInstructionsSize is the rule a project's instructions text over MaxInstructionsBytes breaks.
	ruleInstructionsSize = "instructions-size"
	// ruleInstructionsBoth is the rule a project with instructions and instructions_file breaks.
	ruleInstructionsBoth = "instructions-exclusive"
	// ruleInstructionsBlank is the rule a whitespace-only instructions text breaks.
	ruleInstructionsBlank = "instructions-blank"
	ruleForgeKnown        = "forge-known"
	ruleKindKnown         = "kind-known"
	// ruleRuntimeKind is an opencode worker kind or fallback of a project on hc.
	ruleRuntimeKind = "runtime-kind"
	ruleModelKnown  = "model-known"
	ruleModelOptIn  = "model-opt-in"
	ruleRetired     = "retired-key"
	ruleRegexp      = "regexp-compiles"
	// keyFormalVerify holds a project's formal verification block, whose defaults come from the schema.
	keyFormalVerify = "formal_verify"
	// ruleTrailerKey is a commit_trailers entry that is no trailer token or repeats an earlier one.
	ruleTrailerKey = "trailer-key"
	ruleGlob       = "glob-valid"
	// ruleVerifyHost is a verify_run.host that is not the local host.
	ruleVerifyHost = "verify-host-local"
	// rulePreGoHost is a pre_go_check_host or pre_go_check_timeout without a pre_go_check.
	rulePreGoHost = "pre-go-host-needs-check"
	// ruleAllowRule is a permissions.allow entry that is no valid, non-blanket rule.
	ruleAllowRule = "allow-rule"
	// ruleConfirmToken is an owner_confirm_token_env that names the variable of the owner or the queue token.
	ruleConfirmToken = "confirm-token"
	// ruleProxyCIDR is a trusted_proxy cidr that does not parse or trusts every address.
	ruleProxyCIDR = "proxy-cidr"
	// ruleOIDC is an oidc block with an issuer that is not https, a relative secret file or a wrong redirect_url.
	ruleOIDC = "oidc"
	// ruleAlias is a model alias that points to itself or to an alias, or a price listed under an alias.
	ruleAlias = "model-alias"
	// rulePriceDate is a price whose from is no calendar day, or a second price of a model for one day.
	rulePriceDate = "price-date"
	// ruleFee is a subscription fee of 0 or less.
	ruleFee = "subscription-fee"
	// ruleDrainTimeout is a drain_timeout not above zero or not below StopTimeout.
	ruleDrainTimeout = "drain-timeout"
	// ruleProjectKnown is a trigger or a self_deploy that names no configured project.
	ruleProjectKnown = "project-known"
)

// yamlMidnight is what the YAML parser leaves after an unquoted date such as 2026-11-01.
const yamlMidnight = "T00:00:00Z"

// doc is one parsed, schema-valid config file.
type doc struct {
	path string
	m    map[string]any
	// lines maps the JSON pointer of each key to its line in the file.
	lines map[string]int
}

// tree is the parsed config directory.
type tree struct {
	dir      string
	root     map[string]doc
	projects []doc
}

func (t tree) path(file string) string { return filepath.Join(t.dir, file) }

// readTree parses and validates every file of dir.
func readTree(dir string) (tree, error) {
	t := tree{dir: dir, root: map[string]doc{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return tree{}, fmt.Errorf("%w: %s: %w", ErrRead, dir, err)
	}
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if _, known := rootSchemas[e.Name()]; !known && !e.IsDir() && (ext == extYAML || ext == extYML) {
			return tree{}, fmt.Errorf("%w: %s: unknown config file (rule %s); the directory holds %s and %s/*%s",
				ErrInvalid, t.path(e.Name()), ruleFileKnown,
				strings.Join(slices.Sorted(maps.Keys(rootSchemas)), ", "), dirProjects, extYAML)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rootSchemas)) {
		var hook func(map[string]any) error
		if name == fileFanin {
			hook = func(m map[string]any) error {
				d, _ := m[keyDefaults].(map[string]any)
				return checkRetired(t.path(name), d, "/"+keyDefaults)
			}
		}
		d, err := readDoc(t.path(name), rootSchemas[name], hook)
		if errors.Is(err, fs.ErrNotExist) && name != fileFanin {
			continue
		}
		if err != nil {
			return tree{}, err
		}
		t.root[name] = d
	}
	return t, t.readProjects()
}

// readProjects parses projects/*.yaml in name order.
func (t *tree) readProjects() error {
	entries, err := os.ReadDir(t.path(dirProjects))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrRead, t.path(dirProjects), err)
	}
	for _, e := range entries {
		path := filepath.Join(t.path(dirProjects), e.Name())
		if !e.IsDir() && filepath.Ext(e.Name()) == extYML {
			return fmt.Errorf("%w: %s: a project file ends in %s (rule %s); rename it", ErrInvalid, path, extYAML,
				ruleFileKnown)
		}
		if e.IsDir() || filepath.Ext(e.Name()) != extYAML {
			continue
		}
		if err := validateDoc(schemaName, projectName(path)); err != nil {
			return fmt.Errorf("%w: %s: the file name gives the project name: %w; rename the file", ErrInvalid, path, err)
		}
		d, err := readDoc(path, schemaProject, func(m map[string]any) error { return checkRetired(path, m, "") })
		if err != nil {
			return err
		}
		t.projects = append(t.projects, d)
	}
	return nil
}

func projectName(path string) string { return strings.TrimSuffix(filepath.Base(path), extYAML) }

// readDoc parses path, runs hook on the raw mapping and validates it against the schema at loc.
func readDoc(path, loc string, hook func(map[string]any) error) (doc, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return doc{}, fmt.Errorf("%w: %s: %w; create it (see config/examples)", ErrRead, path, err)
	}
	if err != nil {
		return doc{}, fmt.Errorf("%w: %s: %w", ErrRead, path, err)
	}
	var v any
	if err := yaml.Unmarshal(raw, &v); err != nil {
		return doc{}, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	if v == nil {
		v = map[string]any{}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return doc{}, fmt.Errorf("%w: %s: at /: the file must be a mapping of keys", ErrInvalid, path)
	}
	if hook != nil {
		if err := hook(m); err != nil {
			return doc{}, err
		}
	}
	if err := validateDoc(loc, m); err != nil {
		return doc{}, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	var n yaml.Node
	if err := yaml.Unmarshal(raw, &n); err != nil {
		return doc{}, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	return doc{path: path, m: m, lines: keyLines(&n)}, nil
}

// decodeStrict decodes the mapping m into out with unknown keys rejected.
func decodeStrict(path string, m map[string]any, out any) error {
	raw, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	return nil
}

type faninFile struct {
	Listen        string `yaml:"listen"`
	Store         string `yaml:"store"`
	Log           Log    `yaml:"log"`
	OwnerTokenEnv string `yaml:"owner_token_env"`
	QueueTokenEnv string `yaml:"queue_token_env"`
	// OwnerConfirmTokenEnv names the variable of the token that approves a go or cancel.
	OwnerConfirmTokenEnv string            `yaml:"owner_confirm_token_env"`
	Notify               Notify            `yaml:"notify"`
	Redaction            Redaction         `yaml:"redaction"`
	Models               Models            `yaml:"models"`
	Prices               []Price           `yaml:"prices"`
	Subscription         []SubscriptionFee `yaml:"subscription"`
	Stats                Stats             `yaml:"stats"`
	Metrics              Metrics           `yaml:"metrics"`
	Defaults             map[string]any    `yaml:"defaults"`
	TrustedProxy         *TrustedProxy     `yaml:"trusted_proxy"`
	OIDC                 *OIDC             `yaml:"oidc"`
	DrainTimeout         *Duration         `yaml:"drain_timeout"`
	// TelemetryRetention zero means model.DefaultTelemetryRetention.
	TelemetryRetention Duration `yaml:"telemetry_retention"`
	// EventRetention nil means model.DefaultEventRetention; zero turns the event retention pass off.
	EventRetention *Duration `yaml:"event_retention"`
	// ArchiveAfter nil means model.DefaultArchiveAfter; zero turns the archive pass off.
	ArchiveAfter *Duration   `yaml:"archive_after"`
	SelfDeploy   *SelfDeploy `yaml:"self_deploy"`
	EventRate    EventRate   `yaml:"event_rate"`
	StoreBudget  StoreBudget `yaml:"store_budget"`
	API          API         `yaml:"api"`
	ForgeCalls   ForgeCalls  `yaml:"forge_calls"`
}

type hostsFile struct {
	Hosts map[string]struct {
		Address    string `yaml:"address"`
		Observe    bool   `yaml:"observe"`
		FaninPath  string `yaml:"fanin_path"`
		Workdir    string `yaml:"workdir"`
		TunnelPort int    `yaml:"tunnel_port"`
		MirrorDir  string `yaml:"mirror_dir"`
	} `yaml:"hosts"`
}

type forgesFile struct {
	Forges map[string]Forge `yaml:"forges"`
}

type kindsFile struct {
	Kinds  map[string]WorkerKind `yaml:"kinds"`
	Picker Picker                `yaml:"picker"`
}

// build decodes the parsed tree into a Config and applies the defaults.
func (t tree) build() (Config, error) {
	var f faninFile
	if err := decodeStrict(t.path(fileFanin), t.root[fileFanin].m, &f); err != nil {
		return Config{}, err
	}
	cfg := Config{Dir: t.dir, lines: t.keyLines(), Listen: f.Listen, Store: f.Store, Log: f.Log, OwnerTokenEnv: f.OwnerTokenEnv, QueueTokenEnv: f.QueueTokenEnv, OwnerConfirmTokenEnv: f.OwnerConfirmTokenEnv, Notify: f.Notify, Redaction: f.Redaction,
		Models: f.Models, Prices: f.Prices, Subscription: f.Subscription, Stats: f.Stats, Metrics: f.Metrics, TrustedProxy: f.TrustedProxy, OIDC: f.OIDC,
		TelemetryRetention: cmp.Or(f.TelemetryRetention, Duration(model.DefaultTelemetryRetention)),
		EventRate: EventRate{MaxPerType: cmp.Or(f.EventRate.MaxPerType, DefaultEventRateMax),
			Window: cmp.Or(f.EventRate.Window, Duration(DefaultEventRateWindow))},
		StoreBudget: StoreBudget{SizeMB: cmp.Or(f.StoreBudget.SizeMB, DefaultStoreSizeMB),
			WALMB:          cmp.Or(f.StoreBudget.WALMB, DefaultStoreWALMB),
			GrowthPerDayMB: cmp.Or(f.StoreBudget.GrowthPerDayMB, DefaultStoreGrowthDayMB)},
		API: API{MaxStreams: cmp.Or(f.API.MaxStreams, DefaultAPIMaxStreams),
			StreamWriteTimeout: cmp.Or(f.API.StreamWriteTimeout, Duration(DefaultAPIStreamWriteTimeout)),
			LiveViewers:        cmp.Or(f.API.LiveViewers, DefaultAPILiveViewers)},
		ForgeCalls: f.ForgeCalls.withDefaults(),
		Hosts:      map[string]Host{}, Forges: map[string]Forge{}, WorkerKinds: map[string]WorkerKind{}}
	for i := range cfg.Prices {
		cfg.Prices[i].From = strings.TrimSuffix(cfg.Prices[i].From, yamlMidnight)
		cfg.Prices[i].Checked = strings.TrimSuffix(cfg.Prices[i].Checked, yamlMidnight)
	}
	for i := range cfg.Subscription {
		cfg.Subscription[i].From = strings.TrimSuffix(cfg.Subscription[i].From, yamlMidnight)
	}
	if !filepath.IsAbs(cfg.Store) {
		cfg.Store = filepath.Join(t.dir, cfg.Store)
	}
	if cfg.Log.Format == "" {
		cfg.Log.Format = LogJSON
	}
	if cfg.Notify.Kind == "" {
		cfg.Notify.Kind = NotifyLog
	}
	if cfg.Notify.SignalCLI == "" {
		cfg.Notify.SignalCLI = DefaultSignalCLI
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = LevelInfo
	}
	cfg.EventRetention = Duration(model.DefaultEventRetention)
	if f.EventRetention != nil {
		cfg.EventRetention = *f.EventRetention
	}
	cfg.ArchiveAfter = Duration(model.DefaultArchiveAfter)
	if f.ArchiveAfter != nil {
		cfg.ArchiveAfter = *f.ArchiveAfter
	}
	cfg.DrainTimeout = Duration(DefaultDrainTimeout)
	if f.DrainTimeout != nil {
		cfg.DrainTimeout = *f.DrainTimeout
	}
	if sd := f.SelfDeploy; sd != nil {
		cfg.SelfDeploy = &SelfDeploy{Project: sd.Project, Command: sd.Command,
			RetryAfter: cmp.Or(sd.RetryAfter, Duration(DefaultSelfDeployRetry))}
	}
	var hosts hostsFile
	var forges forgesFile
	var kinds kindsFile
	for file, out := range map[string]any{fileHosts: &hosts, fileForges: &forges, fileWorkerKinds: &kinds} {
		if d, ok := t.root[file]; ok {
			if err := decodeStrict(d.path, d.m, out); err != nil {
				return Config{}, err
			}
		}
	}
	for name, h := range hosts.Hosts {
		cfg.Hosts[name] = Host{Name: name, Address: h.Address, Observe: h.Observe, FaninPath: h.FaninPath, Workdir: h.Workdir,
			TunnelPort: h.TunnelPort, MirrorDir: cmp.Or(h.MirrorDir, DefaultMirrorDirPrefix+name)}
	}
	maps.Copy(cfg.Forges, forges.Forges)
	for name, k := range kinds.Kinds {
		if u := k.Usage; u != nil {
			u.WarnPct, u.Recheck = cmp.Or(u.WarnPct, DefaultUsageWarnPct), cmp.Or(u.Recheck, Duration(DefaultUsageRecheck))
		}
		cfg.WorkerKinds[name] = k
	}
	cfg.Picker = kinds.Picker
	base, err := settingsDefaults()
	if err != nil {
		return Config{}, err
	}
	daemonDefaults, _ := t.root[fileFanin].m[keyDefaults].(map[string]any)
	for _, d := range t.projects {
		m, err := withReviewCheckDefaults(d.m)
		if err != nil {
			return Config{}, err
		}
		if m, err = withVerifyRunDefaults(m); err != nil {
			return Config{}, err
		}
		if m, err = withFormalVerifyDefaults(m); err != nil {
			return Config{}, err
		}
		if m, err = withExploreDefaults(m); err != nil {
			return Config{}, err
		}
		if m, err = withQualityDefaults(m); err != nil {
			return Config{}, err
		}
		merged := merge(merge(merge(map[string]any{}, base), daemonDefaults), m)
		var p Project
		if err := decodeStrict(d.path, merged, &p); err != nil {
			return Config{}, err
		}
		if err := p.Learn.validate(d.path, p.Quality); err != nil {
			return Config{}, err
		}
		p.Name = projectName(d.path)
		p.applyRoles()
		cfg.Projects = append(cfg.Projects, p)
	}
	if cfg.Triggers, err = t.buildTriggers(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
