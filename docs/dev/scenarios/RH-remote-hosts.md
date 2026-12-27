## Remote hosts

`loop: fanin` workers on remote hosts over ssh ([`spec/remote-hosts.md`](../spec/remote-hosts.md),
[ADR-0027](../adr/0027-remote-hosts-over-ssh.md)). RH-1, RH-2, RH-4 and the write helper of RH-11 are tested in `internal/runtime/sshexec`, the run files of RH-11, RH-12 and RH-21 in `internal/sched` and `internal/resultwatch`, the mirror feed of RH-8 and RH-10 in `internal/mirror`, `internal/sched` and `cmd/fanind`, the tunnel of RH-13 to RH-15 in `internal/hosttunnel` and `cmd/fanind`, RH-16 in `internal/runtime/hc`, the guard tier of RH-22 in `internal/sched`, `internal/api` and `cmd/fanind`, the delivery of RH-23 and RH-25 in `internal/sched` and `cmd/fanind`, the health of RH-28, RH-30, RH-31 and RH-42 in `internal/hosthealth`, `internal/sched`, `internal/fleet`, `internal/api`, `cmd/fanin` and `cmd/fanind`, the protocol range of RH-41 in `pkg/faninmcp` and `internal/hosthealth`, the fanin_push route of RH-35 to RH-37 in `pkg/faninmcp`, `internal/sched` and `internal/api`, the Git LFS objects of RH-47 and RH-48 in `internal/sched`; the RH-3 and RH-24 tests are in `internal/runtime/sshexec`, `internal/config`, `internal/sched` and the forge clients, RH-29 in `internal/doctor` and `cmd/fanind`, RH-32 to RH-34 in `internal/config`; the rest is open until the code PRs add their tests; fake `ssh`, `hc`
and `git` on PATH in the integration tests.

**RH-1**
- Every call of the host runner runs `ssh -o BatchMode=yes -o ConnectTimeout=15 <address> -- <argv>` with each
  argument shell-quoted, so an argument with a space or a quote reaches the remote program unchanged.
- Source: —. Test: `internal/runtime/sshexec` `TestRH1QuotesEveryArgument`. Mark: CHANGES (new).

**RH-2**
- An ssh exit 255 is `ErrHostUnreachable` naming the host and the address; any other exit code is the remote
  program's plain `*runtime.ExitError`, and exit 127 is `runtime.ErrProgramMissing`.
- Source: —. Test: `internal/runtime/sshexec` `TestRH2ExitCodes`. Mark: CHANGES (new).

**RH-3**
- With `control_master: true` the argv carries `ControlMaster=auto`, `ControlPath=<state>/ssh/<host>.sock` and
  `ControlPersist=10m`; without it none of the three.
- Source: —. Test: `internal/runtime/sshexec` `TestRH3ControlMaster`; `internal/config` `TestControlMasterKeyRH3`; `internal/hosttunnel` `TestRH3ProbeSharesTheControlConnection`; `internal/hosthealth` `TestRH3HealthProbeSharesTheControlConnection`; `cmd/fanind` `TestControlPathFollowsTheHostKeyRH3`. Mark: CHANGES (new).

**RH-4**
- `Cmd.Dir` and `Cmd.Env` reach the remote command as `cd <dir> &&` and `env K=V`, and `Cmd.Stdin` is passed
  through.
- Source: —. Test: `internal/runtime/sshexec` `TestRH4DirEnvStdin`. Mark: CHANGES (new).

**RH-5**
- A host named by a `loop: fanin` project without `fanin_path`, `workdir` or `tunnel_port` is refused at load
  (rule `remote-host-keys`) naming the host, the project and the key; a host used only by `loop: bash` or
  `observe: true` loads without them.
- Source: —. Test: `internal/config` `TestLoadRemoteHostKeysRH5`, `TestRemoteHostPassesRH5`, `TestDiffRemoteHostKeysRH5`. Mark: CHANGES (new).

**RH-6**
- `mirror_dir` defaults to `mirrors/<host>` under the state dir and the mirror is `<state>/<mirror_dir>/<project>.git`;
  an absolute `mirror_dir` or one with `..` is refused at load.
- Source: —. Test: `internal/config` `TestLoadRemoteHostKeysRH5`, `TestRemoteHostPassesRH5`. Mark: CHANGES (new).

**RH-7**
- A remote spawn runs `git worktree list`, `git worktree add -b <branch> <path> origin/<base>` over the host runner
  and no `git fetch` on the host.
- Source: —. Test: `internal/worktree` `TestRemotePrepareRH7`, `TestRemoteReleaseRH7`, `TestRemoteRemoveRH7`, `TestRemoteRemoveDetachedAndDeleteBranchRH7`, `TestRemoteHostResolverFailsClosedRH7`, `TestLockKeyIsHostAndPathRH7`. Mark: CHANGES (new).

**RH-8**
- Before the spawn `fanind` pushes `refs/remotes/origin/<base>` from the mirror into the remote clone; a task with
  `branch` also gets `refs/remotes/origin/<branch>` before it is adopted. The push only targets
  `refs/remotes/origin/<ref>`, never `refs/heads`; a ref name that is not a plain branch name is refused. A remote
  project's forge repo is read from the mirror's origin.
- Source: —. Test: `internal/mirror` `TestMirrorPathRH6`, `TestFeedFetchesThenPushesRH8`, `TestFeedOnlyTargetsRemoteTrackingRefsRH8`, `TestFeedRefusesRefsHeadsRH8`, `TestFeedCreatesMissingMirrorRH6`, `TestFeedMissingMirrorWithoutOriginFailsRH8`, `TestFeedUnknownHostFailsClosedRH8`; `internal/sched` `TestPrepareTreeFeedsTheBaseFirstOnARemoteHostRH8`, `TestPrepareTreeFeedsAdoptedBranchRH8`, `TestPrepareTreeLocalProjectNeverFeedsRH8`; `cmd/fanind` `TestForgeRepoOfRemoteProjectReadsTheMirrorRH8`, `TestForgeRepoOfLocalProjectKeepsItsCheckoutRH8`, `TestForgeRepoOfRemoteProjectFailsClosedRH8`. Mark: CHANGES (new).

**RH-9**
- The remote clone has no fetchable `origin` and no credential is written to the host: no forge token, git
  credential or `remote.origin.url` appears in any argv or file sent to the host.
- One task runs there from its start to the merged PR: the base is fed, the worktree prepared on the host, `fanin_push`
  delivered by `fanind`, the worktree removed after the merge.
- Source: —. Test: `cmd/fanind` `TestRH9RemoteTaskFromStartToMergedPR` (integration), `TestRH9RemoteHostsAreWired`. Mark: CHANGES (new).

**RH-10**
- A spawn step (the feed, the worktree, the run files) that fails with `ErrHostUnreachable` ends the run failed and
  queues the task behind `spawn_retry` without spending stuck budget; any other feed failure is `ErrGit`. A failed feed fails the start with an error
  naming the host and the fix, and no worktree is prepared.
- Source: —. Test: `internal/mirror` `TestFeedFailuresBlockTheStartRH10`, `TestFeedPushOverADroppedSSHIsUnreachableRH10`; `internal/sched` `TestPrepareTreeFailedFeedPreparesNothingRH10`, `TestPrepareTreeRemoteWithoutFeedFailsClosedRH10`, `TestSpawnUnreachableHostRetriesRH10`. Mark: CHANGES (new).

**RH-11**
- A remote run's `mcp.json` and `settings.json` are written under `<workdir>/runs/<run>/` by one remote `sh -c`
  that writes a tmp file with `umask 077`, `chmod 0600` and `mv -f`; the control host keeps only a 0600 copy of
  `mcp.json` for `Live` and the closed marker. A failed host fails `Prepare`; an unreadable remote `result.json` is
  `ErrUnreadable`, never a result; the skills dir is copied as tar.
- Source: —. Test: `internal/runtime/sshexec` `TestRH11WriteFileWritesTmpThenMoves`; `internal/sched` `TestRH11*`; `internal/resultwatch` `TestRH11*`. Mark: CHANGES (new).

**RH-12**
- The remote MCP config's command is the host's `fanin_path` and its `FANIN_URL` is
  `http://127.0.0.1:<tunnel_port>`; hooks and the status line use the same command and carry no token.
- Source: —. Test: `internal/sched` `TestRH12RemoteMCPConfigNamesFaninPathAndTunnelURL`. Mark: CHANGES (new).

**RH-13**
- Each worker host gets one tunnel `ssh -N ... -o ExitOnForwardFailure=yes -R 127.0.0.1:<tunnel_port>:<listen>`;
  two projects on one host share it; drain stops every tunnel and waits until its process has ended.
- Source: —. Test: `internal/hosttunnel` `TestRH13ArgvBindsLoopbackOnly`, `TestRH13ForwardTarget`,
  `TestRH13OneTunnelPerHost`, `TestRH13DrainStopsEveryTunnelAndWaits`; `cmd/fanind`
  `TestRH13TunnelHostsOnePerWorkerHost`, `TestRH13StartTunnelsWithoutWorkerHostsStops`. Mark: CHANGES (new).

**RH-14**
- A tunnel that exits is started again after 5 s, then 10 s, doubling up to 5 min on the manual clock; one that
  stayed up 5 min starts the next backoff at 5 s again.
- Source: —. Test: `internal/hosttunnel` `TestRH14RestartAfterBackoffDownMeanwhile`, `TestRH14BackoffDoublesToCap`,
  `TestRH14BackoffResetsAfterLongUptime`, `TestRH14StartFailureBacksOff`. Mark: CHANGES (new).

**RH-15**
- A tunnel exit ends no run and frees no slot; the host is `tunnel_down` until it answers again. The tunnel's own
  state is `down` until a probe of the health route through it answers, then `up`; a failed probe or an exit sets
  it `down` with the cause.
- Source: —. Test: `internal/hosttunnel` `TestRH15StateTransitions`, `TestRH15ProbeHitsHealthOverTheHostLoopback`, `TestRH15SupervisorCannotTouchRuns`. Mark: CHANGES (new).

**RH-16**
- A remote run starts with `hc run ... --on <host> --cwd <remote worktree>` and its launch line names the remote
  `mcp.json` and `settings.json`.
- Every later hc call of the run (read, send, keys, get, kill, rm, events) addresses `<host>/<terminal>`.
- An hc answer that the machine is offline is `runtime.ErrStatusUnknown` on a status read, never a finished or gone
  run. A remote `RunSpec` with a path under the control host's run directory is `ErrInvalidSpec`, before any hc call.
- Source: —. Test: `internal/runtime/hc` `TestRH16RemoteArgv`, `TestRH16RemoteOffline`, `TestRH16RemoteSpecValidation`
  (against `testdata/remote-0.1.22.json`). Mark: CHANGES (new).

**RH-17**
- A remote run never starts in herdr or headless: the scheduler refuses a remote spec of another runtime with
  `ErrWorkerKind` before any ssh call.
- Source: —. Test: `internal/sched` `TestRH17RemoteRunStartsInHCOnly`. Mark: CHANGES (new).

**RH-18**
- `fanin_verify` on a remote run runs each step as `sh -c <run>` in the remote worktree over the host runner, and the
  scope check's `git diff` runs there too.
- Source: —. Test: `internal/verify` `TestRemoteVerifyRH18`. Mark: CHANGES (new).

**RH-19**
- Two heavy steps of two runs on one remote host never overlap; a heavy step on another host does not wait.
- Source: —. Test: `internal/verify` `TestRemoteVerifyLeaseRH19`. Mark: CHANGES (new).

**RH-20**
- A verify step whose ssh fails is an error answer (500), never `fail` or `pass`, and the push guard denies on it.
- Source: —. Test: `internal/verify` `TestRemoteVerifyFailuresRH20`, `TestGuardDeniesOnUnreachableVerifyRH20`. Mark: CHANGES (new).

**RH-21**
- A remote run's settings deny `Bash(git push *)`, `Bash(gh *)` and `Bash(git remote *)` on top of the usual deny
  list; a local run's do not; the remote prompt points at `fanin_push`.
- Source: —. Test: `internal/sched` `TestRH21RemoteSettingsDenyPushAndGhLocalUnchanged`, `TestRH21RemotePromptPointsAtFaninPush`. Mark: CHANGES (new).

**RH-22**
- `fanin_push` runs the push guard's tier first; anything but `pass` answers that outcome and fetches and pushes
  nothing. A local run may call `fanin_push` too. The run's worktree has the run's branch checked out at one commit
  before and after the tier, else the push is refused. The push counts as a verify run in the drain (RP-20).
- The tier starts with the test-first order of `git push` (GD-13 to GD-16), read in the run's worktree, over ssh for a
  remote run: both ways to push refuse the same commits with the same commit, files and fix, and let the same exempt
  changes through. An order that cannot be computed or a host that cannot be reached refuses the push. The refusal
  gives a local run the `--force-with-lease` command for a pushed branch and never sends a remote run to `git push`.
- Source: —. Test: `internal/sched` `TestRH22PushRunsTheGuardTierFirst`, `TestRH22PushChecksTheCommitItDelivers`, `cmd/fanind` `TestRH22PushGuard`,
  `TestRH22PushGuardChecksTheTestFirstOrder`, `TestRH22RemotePushOfABrokenOrderIsRefused` (integration), `internal/guard`
  `TestBothPushesRefuseTheSameCommitsRH22`, `TestOrderRefusalNamesTheWayOnRH22`, `TestPushToolOrderUnreadableRH22`,
  `internal/api` `TestRH22PushTierIsCountedInTheDrain`,
  `internal/api` `TestRH35PushRoute` (`RH-22_refusing_guard_is_403_with_the_outcome`). Mark: CHANGES (new).

**RH-23**
- `fanin_push` fetches the run's branch from the remote worktree into `refs/fanin/remote/<branch>` of the mirror and
  pushes it to `origin` without `+` or `--force`; a non-fast-forward refusal is `ErrPushRejected`, pushed once and
  opens no PR. Nothing but the refs of RH-39 is written to the host; the fetch carries only the host runner's ssh options.
- Source: —. Test: `internal/sched` `TestRH23RemoteDeliveryFetchesIntoTheMirrorAndPushesFastForwardOnly`,
  `TestRH23NonFastForwardIsRejectedWithoutRetryOrPR`, `cmd/fanind` `TestRH23PushHostsAreTheSSHHostsOfHostsYAML`. Mark: CHANGES (new).

**RH-24**
- `fanin_push` refuses, before any push, a run branch that is the base, `main`, `master` or protected on the forge.
- Source: —. Test: `internal/sched` `TestRH24ProtectedBranchIsRefusedBeforeAnyPush`, `TestRH24PusherKeepsTheDelivererRefusal`, `TestRH36PushRefusesEveryBranchButTheRunsOwn`; `internal/forge/github`, `internal/forge/gitea` `TestBranchProtectedRH24`. Mark: CHANGES (new).

**RH-25**
- A first `fanin_push` opens the PR through the forge client and answers `opened: true`; a later one reuses the open
  PR of the branch and answers `opened: false`; a failed fetch, push or forge call answers an error naming the step.
- Source: —. Test: `internal/sched` `TestRH25SecondPushReusesTheOpenPR`, `TestRH25FirstPushOpensWithTheWorkersTitleAndBody`,
  `TestRH25LocalRunPushesFromTheCheckout`, `TestRH25EveryFailedStepIsAnErrorNamingIt`, `TestRH25PushPRBodyNamesTaskAndRun`,
  `cmd/fanind` `TestRH25PushDeliveryUsesTheProjectsForge`. Mark: CHANGES (new).

**RH-26**
- A due remote worktree, branch, run directory and terminal are removed over the host runner and hc, and the
  mirror's `refs/fanin/remote/<branch>` goes with the merge cleanup.
- A dirty or unpushed worktree stays. A run directory that is no direct child of `<workdir>/runs/`, or an empty run ID,
  is refused before any command; a removal that fails half way keeps its row and is done again.
- Source: [spec](../spec/remote-hosts.md#reaper-rh-26-rh-27). Test: `internal/sched/reaper_remote_test.go`, `internal/cleanup` `TestCleanupMirrorRef`,
  `cmd/fanind` `TestRH26TheMergeCleanupDeletesTheMirrorRef`. Mark: CHANGES (new).

**RH-27**
- While a host is not `up` the reaper removes nothing there, marks nothing gone, clean, dirty or pushed, writes no
  `resource_kept`, sets `last_error` `unreachable`, spends no `ReapPerPass` try, and removes the resource at the
  first pass after the host is `up`.
- Source: [spec](../spec/remote-hosts.md#reaper-rh-26-rh-27). Test: `internal/sched/reaper_remote_test.go`, `cmd/fanind`
  `TestRH27TheMergeCleanupWaitsForTheHost`. Mark: CHANGES (new).

**RH-28**
- The probe sets a host `unreachable` on ssh failure or an unreadable answer, else `version_mismatch` on a protocol
  number outside the served range or on none, else `tunnel_down` without a tunnel answer, else `up`; each change appends one `host_state`
  event and a host is `unreachable` until its first probe.
- Source: —. Test: `internal/hosthealth` `TestRH28ProbeStates`, `TestRH28UnreachableUntilTheFirstProbe`, `TestRH28EachChangeIsRecordedOnce`, `TestRH28AFailedRecordIsTriedAgain`, `TestRH28BuildVersion`; `cmd/fanin` `TestRH28HostProbe`; `cmd/fanind` `TestRH28EveryTunnelHostIsProbed`, `TestRH28ChangeAppendsOneHostStateEvent`. Mark: CHANGES (new).

**RH-29**
- `fanin doctor` prints one `remote-host` row per worker host, failing on ssh, the protocol number, `fanin_path`, `workdir`,
  `hc machine ls`, the tunnel, a missing worker login or a missing mirror of a project that lists the host, each with
  its fix. `fanind` keeps a tunnel to every listed host.
- `fanin doctor` also prints the rows `host-ssh`, `host-hc`, `host-fanin`, `host-tools`, `host-clone`, `host-tunnel` and
  `host-disk` per host a `loop: fanin` project lists, each with its fix; a build of the remote `fanin` other than fanind's
  fails `host-fanin`, and an unreachable host fails `host-ssh` and skips the rows that need it, naming it.
- Source: —. Test: `internal/doctor` `TestRH29RemoteHostRow`, `TestRH29HostRowsOK`, `TestRH29HostRowsFail`, `TestRH29UnreachableHostSkipsTheDependentRows`, `TestRH29NoFaninSkipsTheTunnelRow`, `TestRH29NoRowsWithoutAListedHost`, `TestRH29HostHCFailsClosed`, `TestRH29HostHCOnline`, `TestRH29HostFaninUsesTheBinaryBuild`; `cmd/fanind` `TestRH29TunnelHostsCoverEveryListedHost`. Mark: CHANGES (new).

**RH-30**
- `GET /api/v1/snapshot` `hosts` and `fanin status` show each host's state and, when it is not `up`, the cause.
- Source: —. Test: `internal/fleet` `TestRH30HostsCarryTheProbedState`; `internal/api` `TestHostLoad`; `cmd/fanin` `TestRH30StatusHostLines`. Mark: CHANGES (new).

**RH-31**
- A host that is not `up` gets no spawn, handover or fix run, with the admission reason `host <name> <state>`, and its
  live runs show status `unknown`: no run ends, stalls or idles on it. A nudge or handover due meanwhile runs once
  the host is `up`, and a run is observed again with a fresh stall window.
- Source: —. Test: `internal/sched` `TestHostGateHoldsStarts`, `TestHostGateLiveRuns`, `TestHostGateHoldsSteps`, `TestHostGateSparesLocalRuns`. Mark: CHANGES (new).

**RH-32**
- A project on a remote worker host with `worker_runtime: herdr` or no `worker_runtime` is refused at load
  (rule `remote-runtime-hc`).
- Source: —. Test: `internal/config` `TestLoadRemoteHostKeysRH5`. Mark: CHANGES (new).

**RH-33**
- A project on a remote worker host with an opencode `worker_kind` or `fallback` is refused at load
  (rule `remote-no-opencode`).
- A Claude kind with an `endpoint` is accepted there.
- Source: —. Test: `internal/config` `TestLoadRemoteHostKeysRH5`. Mark: CHANGES (new).

**RH-34**
- A project with `verify_run` whose first host is a worker host is refused at load (rule `verify-run-home-local`); the
  error names `/verify_run`, the first host and the fix: put `local` first in `hosts`, or drop `verify_run`. With
  `local` first the project loads with any worker hosts after it; with `local` alone it loads as before.
- Source: —. Test: `internal/config` `TestLoadRemoteHostKeysRH5`, `TestRH34VerifyRunNeedsTheControlHostAsHome`.
  Mark: CHANGES (changed).

**RH-35**
- `POST /api/v1/runs/{id}/push` (`fanin_push`) checks the run token first: a missing or wrong token is 401 and a run
  that is not its task's current, live run is 409; neither reaches the `sched.Deliverer`.
- Source: —. Test: `internal/sched` `TestRH35PushChecksTheRunTokenFirst`, `internal/api` `TestRH35PushRoute`. Mark: CHANGES (new).

**RH-36**
- `fanin_push` delivers only the run's registered branch: another branch, a refspec, a forced or full ref, and the
  run's own branch when it is the base, `main` or `master`, are 403 naming the branch and the fix; a `force`
  argument is invalid; none reaches the `sched.Deliverer`.
- A local run has no registered branch before its result. Its push registers the named branch and delivers it only
  when the run's own worktree has it checked out and it is not the base, `main` or `master`. A detached head, an
  unreadable or missing worktree, or another checked-out branch is 403 naming the branch and telling the worker to
  `git push` and report `done_pr`; nothing is stored. A remote run has the branch of its prepared worktree registered
  from its start; one without a branch is refused.
- Source: —. Test: `internal/sched` `TestRH36PushRefusesEveryBranchButTheRunsOwn`, `TestRH36PushRegistersTheWorktreeBranchOfALocalRun`, `TestRH36PushNeverRegistersABranchOnTheWorkersWordAlone`, `TestRH36RemoteRunRegistersItsPreparedBranch`, `internal/api` `TestRH35PushRoute`, `pkg/faninmcp` `TestRH37PushTool`. Mark: CHANGES (new).

**RH-37**
- `fanin_push` takes `branch` and optional `title` and `body`, hands them to the `sched.Deliverer` and answers its
  PR. A Deliverer's `faninmcp.ErrPushRefused` (a protected branch, RH-24) stays a 403 refusal; any other Deliverer
  error, or an answer without a PR number or URL, is 502 `delivery_failed`. Both are tool errors, never a success.
- Source: —. Test: `internal/sched` `TestRH37DelivererErrorIsNeverSuccess`, `TestRH24PusherKeepsTheDelivererRefusal`, `pkg/faninmcp` `TestRH37PushTool`, `TestRH37PushToolSchema`. Mark: CHANGES (new).

**RH-38**
- What `fanind` reads of a remote project outside a run's worktree (review, clash and intake file lists, scope files,
  pre-go check) it reads in the project's mirror; without one each is an error, and the host's path is never opened on
  the control host.
- The picker, plan, triage and arbiter runs read files, so each gets its own detached checkout of `origin/<base>`,
  fetched right before and removed after the run; the plan's scope paths are checked against `origin/<base>`. A failed
  fetch or checkout is an error before the run. The first run after a start removes checkouts a stopped `fanind` left.
- Source: —. Test: `cmd/fanind` `TestRH38ControlSideOfARemoteProjectIsTheMirror`, `TestRH38HeadlessKindsReadABaseCheckout`, `TestRH38HeadlessKindsFailWithoutABaseCheckout`, `TestRH38HeadlessRunsSeeOriginsCurrentBase` (integration), `TestRH38ScopeReadsTheMirrorsBase`, `TestRH38TrackedFilesOfARemoteProjectComeFromTheMirror`. Mark: CHANGES (new).

**RH-39**
- `fanind`'s own git work in a remote worktree runs on the host; its push and fetch of `origin` go through the mirror,
  a push never forced. After each push, also a rejected one of `fanin_push`, `origin/<base>` and `origin/<branch>` are
  fed back to the host; a failed feed is an error.
- Source: —. Test: `internal/sched` `TestRH39DeliveryFeedsTheBranchBack`, `TestRH39PushTreePushesThroughTheMirror`; `cmd/fanind` `TestRH39HostGitRunsWhereTheWorktreeIs`, `TestRH39HostGitReachesOriginThroughTheMirror`, `TestRH39MirrorFeedSetsTheFetchRefspecOnce`, `TestRH39GitWorkInARemoteWorktree` (integration). Mark: CHANGES (new).

**RH-40**
- The Stop hook judges a remote run's unpushed commits against `origin/<branch>`, which `fanind` feeds back after each
  `fanin_push`, as the host's clone has no upstream. A delivered run may stop; an undelivered commit, a branch never
  delivered, a detached head or an unreadable answer refuses the stop once, with `fanin_push` as the fix, never `git push`.
- Source: —. Test: `internal/guard` `TestStopRemoteRunRH40`. Mark: CHANGES (new).

**RH-41**
- A host's protocol number decides `version_mismatch`: none, below `MinProtocol` and above `Protocol` are refused with a
  cause that names the fix; in range the host is judged by its tunnel alone, a dev build like any other.
- Source: —. Test: `pkg/faninmcp` `TestRH41ProtocolBounds`; `internal/hosthealth` `TestRH41ProbeProtocol`. Mark: CHANGES (new).

**RH-42**
- An `up` host whose build is not fanind's shows the note `other build <version>` in `snapshot.hosts` (`state_note`) and
  `fanin status`; a change of the note alone appends no `host_state` event.
- Source: —. Test: `internal/hosthealth` `TestRH42NoteChangeAppendsNoEvent`; `internal/fleet` `TestRH42HostsCarryTheNote`; `internal/api` `TestHostLoad`; `cmd/fanin` `TestRH42StatusHostLines`. Mark: CHANGES (new).

**RH-43**
- A `fanin_push` with a body on a branch whose PR is open sets that body, and the title if given, on the PR through the
  forge client (GitHub and Gitea), also when the head did not move, and answers `updated: true`. Without a body, or with
  a title alone, the PR stays as it is. An unreadable PR or a refused update is an error naming the PR, never a success.
- Source: owner task fanin-1658. Test: `internal/sched` `TestRH43PushSetsTheTextOfTheReusedPR`, `TestRH43FailedTextUpdateIsAnError`; `internal/forge/github`, `internal/forge/gitea` `TestSetTextRH43`; `pkg/faninmcp` `TestRH37PushTool`, `TestLD5RH43RaisedTheProtocolOnly`. Mark: CHANGES (new).

**RH-44**
- The text update keeps every line fanind itself wrote into the live body: those the new body lacks lead it, each once.
  All other text is replaced, and the trailers at the end of the new body stay its last paragraph.
- Source: owner task fanin-1658. Test: `internal/sched` `TestRH44TextUpdateKeepsFanindsLines`. Mark: CHANGES (new).

**RH-45**
- `fanin_push` reuses and changes only the PR whose head is the run's branch in the project's repository; a fork's PR
  with the same branch name and every other PR stay untouched.
- Source: owner task fanin-1658. Test: `internal/sched` `TestRH45OnlyTheRunsOwnPRIsTouched`; `internal/forge/github`, `internal/forge/gitea` `TestListOpen`. Mark: CHANGES (new).

**RH-46**
- The tool description, the remote prompt note, the fix step of the worker prompt, the fix, review and hygiene nudges,
  the description hint and the `done_pr` refusal of AW-66 tell the worker to correct the PR text with `gh pr edit` or a
  `fanin_push` with the whole new body.
- Source: owner task fanin-1658. Test: `internal/prompt` `TestRH46PromptsNameTheWayToCorrectThePRText`; `internal/sched` `TestRH46WorkersAreToldHowToCorrectThePRText`; `pkg/faninmcp` `TestRH37PushToolSchema`; `internal/report` `TestReportDescriptionAW66`. Mark: CHANGES (new).

**RH-47**
- Before the mirror pushes a remote branch to origin (`fanin_push` and `BranchDelivery.PushTree`), the Git LFS objects
  that the pointers in its new commits name, and no others, are read from the host's clone, checked against their sha256,
  stored in the mirror and uploaded with fanind's credential; the ref is pushed after that. An object the host lacks is
  skipped when origin's history has its pointer.
- A branch without pointers in its new commits runs no git-lfs command and nothing on the host.
- Source: owner task fanin-1681. Test: `internal/sched` `TestRH47LFSObjectsReachOriginBeforeTheRef`, `TestRH47ABranchWithoutPointersRunsNoLFSCommand`. Mark: CHANGES (new).

**RH-48**
- An object missing on the host, a content whose sha256 is not its name, a control host without git-lfs, a refused
  upload and any unreadable answer on the way stop the push before the ref moves, with an error that names the object
  or the tool and what to do next. The host gets no credential, environment or stdin.
- Source: owner task fanin-1681. Test: `internal/sched` `TestRH48LFSFailureStopsThePushBeforeTheRef`. Mark: CHANGES (new).
