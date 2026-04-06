# orxtr2

`orxtr2` is a lightweight local CLI for codex-first workspace execution. It keeps the runtime contract simple: one request, one current run, one readable set of phase outputs, while expressing the original multi-review catalog and provider intent in config.

## Standard Flow

The product standard catalog now mirrors the original request more closely:

- `plan1`
- `plan2`
- `implement`
- `check`
- `review`
- `fix`
- `review2`
- `fix2`
- `acceptance`

The deterministic path is readable by default:

- `plan1 -> plan2 -> implement -> check -> review -> fix -> review2 -> fix2 -> acceptance`
- `check` or `review` retryable insufficiency routes to `fix`
- `review2` retryable insufficiency routes to `fix2`
- acceptance failure retries from `implement` while its budget remains

Phase artifacts live under `.orxtr2/current/phases/` as `plan1.md`, `plan2.md`, `implement.md`, `check.md`, `review.md`, `fix.md`, `review2.md`, `fix2.md`, and `acceptance.md`.

## Commands

```bash
go run ./cmd/orxtr2 init
go run ./cmd/orxtr2 doctor
go run ./cmd/orxtr2 doctor --json
go run ./cmd/orxtr2 run "README と CLI を整理して go test ./... を通す"
go run ./cmd/orxtr2 run -f request.md
go run ./cmd/orxtr2 show status
go run ./cmd/orxtr2 show status --json
go run ./cmd/orxtr2 show router --json
go run ./cmd/orxtr2 show detail
go run ./cmd/orxtr2 show phase implement
```

`doctor` reports `workspace_root`, `invocation_cwd`, `execution_root`, config source, provider health, phase-level preferred/fallback resolution, worktree state, backup state, and acceptance commands. `show status` uses the same vocabulary for the current run. `show router --json` exposes the latest router decision, including `reason_code` and a normalized `policy` so deterministic routing, acceptance exceptions, and fallback exceptions stay distinguishable.

The JSON surfaces are intentionally stable now:

- `doctor --json` always returns `version`, `config_source`, `current_run`, `worktree`, `backup`, and `acceptance`
- `show status --json` always returns `version`, `config_source`, `current_run`, `worktree`, and `backup`, even when there is no current run or the workspace config is broken
- `current_run` keeps the same shape across `running`, `retryable_error`, `blocked`, and `done`, including `phase_runs`, `completed_phases`, timestamps, and last artifact paths
- `backup` always returns `path`, `next_path`, and `replacement_policy`, so `current.next` and `current.bak` are machine-visible
- `show router --json` always returns `version`, `path`, and `router.present`, plus `reason_code` and `policy` when a decision exists

`show status` is intended to be polled while `run` is active. The status file is written before each phase starts, and the displayed phase index is the catalog position rather than the cumulative retry count. Use `phase_runs` and `completed_phases` to understand loops and retries.

## Config And Runtime Boundary

`.orxtr2/config.json` is workspace-owned configuration. It is not runtime-generated and is no longer ignored by default. Check it in if the workspace should share the same catalog, provider, worktree, and acceptance settings.

If you want a checked-in template without making it active, keep `.orxtr2/config.sample.json` in the repo and let `doctor` show it as the current config source when `config.json` is absent.

Runtime-generated state is limited to:

- `.orxtr2/current/`
- `.orxtr2/current.next/`
- `.orxtr2/current.bak/`
- the managed worktree root outside the repo when worktrees are enabled

## Runtime Layout

```text
.orxtr2/
  config.json
  config.sample.json
  current/
    request.md
    detail.json
    status.json
    worktree.json
    phase-catalog.json
    context/
      handoff.md
      inputs.json
    phases/
      01-plan1/
      02-plan2/
      03-implement/
      04-check/
      05-review/
      06-fix/
      07-review2/
      08-fix2/
      09-acceptance/
    router/
      01.json
      latest.json
  current.bak/
```

`current.next/` is a staging directory. A new run is written there first, then promoted into `current/` only after the initial runtime state is ready. The previous `current/` is moved to `current.bak/` during that promotion.

`current.bak/` is the previously promoted run snapshot. It is retained for crash safety and quick inspection, then replaced on the next successful promotion from `current.next/` into `current/`.

Managed worktrees are retained for inspection after a run, then cleaned up at the start of the next `orxtr2 run` before reuse. The policy and fallback reason are written into `.orxtr2/current/worktree.json` and surfaced by `doctor` / `show status`.

Provider diagnostics now carry an explicit next step in both text and JSON. `doctor --json` includes `provider_health[].next_action`, and `doctor` also shows per-phase resolution such as "preferred claude unavailable, fallback codex ready". That means claude/opus-preferred phases remain diagnosable without breaking `doctor`, `run`, or `show` in codex-only environments.

## Request And Routing Notes

Request normalization accepts both sectioned Markdown and plain-text labels such as `Goal:`, `Tasks:`, `Done when:`, `Constraints:`, `Forbidden actions:`, and `Allowed assumptions:`. Numbered lists, mixed paragraph-plus-bullet sections, inline labels, and short paragraph lists are merged into the normalized request detail. `Done when:` and constraint paragraphs are split into sentence-level items when that is clearer, while obviously vague completion text falls back to the compiler pass unless a more concrete sibling item is present.

Routing is deterministic on the happy path:

- `plan1 -> plan2 -> implement -> check -> review -> fix -> review2 -> fix2 -> acceptance`
- terminal phase states stay terminal unless the policy has a defined verification loop
- `check` / `review` retryable insufficiency continues to `fix`
- `review2` retryable insufficiency continues to `fix2`
- acceptance success finishes the run
- acceptance failure retries from `implement` only while implement budget remains

The router model is reserved for exception handling, primarily acceptance failures or cases where the deterministic policy cannot explain the next step. Router decisions record whether they came from `deterministic`, `model_exception`, `acceptance_exception`, or `fallback_exception`.

## Verification

Normal local verification:

```bash
go test ./...
go build ./cmd/orxtr2
```

Optional real codex smoke path with a lightweight model:

```bash
ORXTR2_E2E_CODEX=1 go test ./internal/app -run TestE2ECodexMiniFlow -count=1
```

That smoke test is opt-in, requires working codex credentials, and keeps the lightweight path codex-mini-first even under the 9-phase catalog. It forces `gpt-5.4-mini` for compiler, router, and agent phases, runs with `--worktree off` in a temp repo, can be launched from a subdirectory, and verifies final `task_state`, the router terminal decision, a concrete file change, acceptance verification scope, and the JSON status/router surfaces.

The default Go acceptance heuristic is intentionally small but less `orxtr2`-specific now:

- always add `go test ./...`
- prefer `go build ./cmd/orxtr2` when that target exists
- otherwise prefer the only `cmd/*` target when there is exactly one
- otherwise fall back to `go build ./...`

`doctor` prints the heuristic reason so the default is easy to audit before the first run. The standard provider policy is:

- `plan1`, `review`, and `review2`: prefer `claude-opus-4-6` with codex `gpt-5.4 high` fallback
- `plan2`: codex `gpt-5.4 high`
- `implement`, `fix`, and `fix2`: codex `gpt-5.4 medium`
- `check`: codex `gpt-5.4-mini medium`
- `acceptance`: configured shell commands

If the preferred provider is unavailable, `doctor` shows why and whether fallback can run. Auth failures point to `codex login` or `claude login`, capability failures point to upgrading the relevant CLI, structured-output failures mention the expected flags, and repo-check failures explain when git-repo context matters.

## Constraints

- No global config.
- No mission history or resume flow.
- No approval/promote/list/report commands.
- Worktree metadata stays under `.orxtr2/current/`; the managed worktree itself is created outside the repo when possible.
