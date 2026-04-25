# orxtr2

`orxtr2` is a local CLI for codex-first workspace execution. It keeps the runtime contract small: one request, one active run per workspace, deterministic phase routing on the happy path, and readable artifacts under `.orxtr2/current/`.

## Requirements

- Go 1.26+
- git
- Unix-like platform for `orxtr2 run` (`run.lock` and acceptance execution are only supported on Unix-like systems in this build)
- `codex` CLI for the default runtime
- `claude` CLI is optional; the default `plan` and `review` phases prefer Claude Opus 4.6 and fall back to Codex when needed

## Quick Start

Build the local binary:

```bash
make build
./orxtr2 init
./orxtr2 doctor
./orxtr2 run "README と CLI の説明を最新化する"
./orxtr2 show status
./orxtr2 show router --json
```

Run without building if you prefer:

```bash
go run ./cmd/orxtr2 init
go run ./cmd/orxtr2 doctor --json
go run ./cmd/orxtr2 run -f request.md
go run ./cmd/orxtr2 show detail
go run ./cmd/orxtr2 show phase implement
```

Install to `~/.local/bin`:

```bash
make install
```

## Default Flow

The default phase catalog is:

```text
plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance
```

Each phase also supports optional `timeout_seconds`; `0` keeps the current no-timeout behavior.

Default provider policy:

| Phase | Kind | Default | Fallback |
| --- | --- | --- | --- |
| `plan` | agent / inspect | `claude-opus-4-6 high` | `codex gpt-5.4 high` |
| `implement` | agent / mutate | `codex gpt-5.4 medium` | none |
| `check` | agent / inspect | `codex gpt-5.4-mini medium` | none |
| `inspect` | agent / mutate | `codex gpt-5.4-mini medium` | none |
| `review` | agent / inspect | `claude-opus-4-6 high` | `codex gpt-5.4 high` |
| `fix` | agent / mutate | `codex gpt-5.4 medium` | none |
| `inspect2` | agent / mutate | `codex gpt-5.4-mini medium` | none |
| `acceptance` | command | configured shell commands | none |

Deterministic routing rules:

- normal path: `plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance`
- `check` or `review` with retryable insufficiency routes to `fix`
- `inspect` supplements gaps left by `check` before `review`
- `review` with `clean` skips both `fix` and `inspect2` and continues to `acceptance`
- `fix` reruns the nearest earlier `review*` while that review still has budget
- `inspect2` is only meaningful after `fix` and runs before `acceptance` on the post-fix path
- a final `review` pass with `issues_found` blocks instead of chaining into another unchecked acceptance path
- acceptance failure retries from `implement` while its run budget remains

The router model is reserved for exception handling when the deterministic policy is not enough.

## Commands

Core commands:

```bash
./orxtr2 init
./orxtr2 doctor
./orxtr2 doctor --json
./orxtr2 run "request text"
./orxtr2 run -f request.md
./orxtr2 run --provider codex "force all agent phases onto codex"
./orxtr2 run --worktree off "run in place"
./orxtr2 run --worktree best_effort "allow in-place fallback when worktree setup fails"
./orxtr2 show status
./orxtr2 show status --json
./orxtr2 show detail
./orxtr2 show trace --json
./orxtr2 show lessons
./orxtr2 show config
./orxtr2 show router --json
./orxtr2 show health --json
./orxtr2 show phase review
```

Notes:

- `doctor` reports workspace roots, config source, provider health, phase resolution, worktree status, backup status, and acceptance commands.
- `show status` is intended to be polled while `run` is active.
- `show phase <name>` prints the latest artifact path for that phase.
- `run --provider <name>` rewrites agent-phase provider selection to a compatible profile for that provider.
- `run --worktree auto` is fail-closed: if `orxtr2` cannot secure an isolated managed worktree, the run stops instead of mutating the source repo in place.
- When worktree mode is enabled, the source tree must be clean before the run starts. Tracked, staged, and untracked user changes abort the run.
- `run --worktree best_effort` is the only mode that permits an in-place fallback after worktree setup or prerequisite checks fail.

## Config

Workspace-owned config lives in `.orxtr2/config.json`. Check it in when the workspace should share the same phase catalog, provider policy, worktree policy, and acceptance commands.

If you want a checked-in template without making it active, keep `.orxtr2/config.sample.json` in the repo. When `config.json` is absent, `doctor` reports the sample file as the current config source.

Runtime-generated state is limited to:

- `.orxtr2/current` (symlink to the latest run under `runs/`)
- `.orxtr2/runs/`
- `.orxtr2/current.legacy/` during one-time migration from the legacy layout
- `.orxtr2/run.lock`
- the managed worktree root outside the repo when worktrees are enabled

Each workspace allows one active `orxtr2 run` at a time. Use a separate clone if you need parallel runs.

## Runtime Layout

```text
.orxtr2/
  config.json
  config.sample.json
  runs/
    run-20260408T143022-a3f1/
      request.md
      detail.json
      status.json
      trace.jsonl
      lessons.md
      worktree.json
      phase-catalog.json
      context/
        handoff.md
        inputs.json
      phases/
        01-plan/
          prompt.md
          result.json
          plan.md
        02-implement/
          prompt.md
          result.json
          implement.md
        03-check/
          prompt.md
          result.json
          check.md
        04-inspect/
          prompt.md
          result.json
          inspect.md
        ...
        NN-acceptance/
          prompt.md
          result.json
          acceptance.md
      router/
        01.json
        latest.json
  current -> runs/run-20260408T143022-a3f1
  current.legacy/
```

Each run gets its own immutable artifact directory under `runs/`. `current` is a symlink to the latest run, so `show status`, `show router`, and `show phase` continue to read through `.orxtr2/current/...` even though artifacts are retained by run ID.

When worktree mode is enabled, the managed worktree path is also run-scoped by default. The source repo remains the canonical store for `.orxtr2/runs/`, and the managed worktree gets a thin `.orxtr2/` mirror with symlinks for `config.json`, `config.sample.json`, `runs`, `current`, and `run.lock`. From the managed worktree, `.orxtr2/current` is intentionally a two-hop symlink that resolves through the source repo's `current` symlink so it always follows the latest activated run, and `.orxtr2/run.lock` keeps managed-worktree runs in the same lock domain as the source repo.

If an older workspace still has `.orxtr2/current/` as a real directory, the next successful run migrates it to `.orxtr2/current.legacy/` before creating the `current` symlink.

Managed worktrees are retained after a run for inspection, then cleaned up best-effort at the start of the next run. When worktree mode is `auto`, `orxtr2` fails the run if it cannot prepare the managed worktree, cannot verify source-tree cleanliness, or finds a dirty source tree. Only `--worktree best_effort` permits an in-place fallback, and the fallback reason is recorded in `.orxtr2/current/worktree.json`.

If `worktree.root` is explicitly configured, that fixed path is used as-is and run-scoped path isolation is disabled for that workspace. In that mode, stale cleanup still depends on the previous run being removed successfully before the next `git worktree add`.

If an agent phase fails before returning structured output, `orxtr2` writes `.orxtr2/current/phases/<nn>-<phase>/diagnostic.json` with provider/model/effort and any available structured diagnostic details from the provider error.

For `check`, `inspect`, `review`, and `fix`, each phase `result.json` may also contain structured verification data such as `verified_criteria`, `issues`, and `addressed_issues`. These are internal runtime artifacts; the documented CLI JSON surfaces remain unchanged.

## Request Handling And Observability

Request normalization accepts either structured Markdown sections or plain-text labels such as:

- `Goal:`
- `Tasks:`
- `Done when:`
- `Constraints:`
- `Forbidden actions:`
- `Allowed assumptions:`
- Japanese labels such as `目的:`, `やること:`, `終わり:`, `禁止:`, `前提:`, and `メモ:`

When the request is too fuzzy for the local parser, `orxtr2` asks the compiler model to normalize it. If that compiler pass is unavailable, the run still continues with the raw request as the goal, a conservative default task, and a note in `detail.json` explaining the fallback.

Stable JSON surfaces:

- `doctor --json` always includes `version`, `config_source`, `current_run`, `worktree`, `backup`, and `acceptance`
- `show status --json` always includes `version`, `config_source`, `current_run`, `worktree`, and `backup`
- `show router --json` always includes `version`, `path`, and `router.present`, plus routing details when a decision exists
- `current_run.run_state` may be `running`, `interrupted`, or `finished`

Finished runs also include a deterministic quality gate under `current_run.quality`. `task_state=done` remains the compatibility signal, while `quality.completion` explains how strong that completion is:

- `done_verified`: done_when criteria were present, acceptance commands passed, and no quality risks remained
- `done_unverified`: the run completed, but completion evidence was weak or acceptance coverage was missing
- `done_with_risks`: the run completed with open items, risks, low handoff confidence, or runtime fallbacks
- `not_done`: the run ended before a completed outcome

Non-verified completions are also surfaced as `quality gate:` warnings so plain `orxtr2 run` output does not hide weak evidence.

Each run also writes `.orxtr2/current/trace.jsonl`, a compact event log for run start, prompt preparation, phase start/completion, router decisions, and quality-gate outcomes. Phase prompt byte sizes are recorded there; prompts above the soft budget become `prompt budget:` warnings. Trace write failures are warnings only; they do not block the main run.

Runtime artifacts under `.orxtr2/runs/` are written with private permissions by default (`0700` directories and `0600` files) because prompts, raw requests, traces, and handoffs may contain sensitive workspace context. Exported run-context files use the same private defaults.

Finished runs also write `.orxtr2/current/lessons.md`, a compact deterministic note that carries forward quality reasons, open items, risks, runtime warnings, and next-run hints. `orxtr2 show health` validates the current run's status, detail, phase catalog, router decision, handoff, trace, and lessons artifacts.

Repo-local context can be provided through `.orxtr2/profile.md` and `AGENTS.md`. Both are added to phase prompts with truncation so workspace-specific conventions can guide the run without turning old artifacts into an unbounded context chain.

Each phase records a lightweight capability policy (`write_files`, `network`, and optional command allowlist) in config and phase prompts. The current implementation is advisory and auditable rather than a hard sandbox.

Acceptance commands are executed from workspace config through the local shell, so treat `.orxtr2/config.json` as trusted project configuration and review it before running untrusted workspaces.

After each completed phase, `orxtr2` asks the router model to compile an AI handoff under `.orxtr2/current/context/handoff.md`. The handoff translates the raw phase result, generated artifacts, and working-tree evidence into a concise bridge for the next phase: completed work, evidence, changed files, open items, risks, confidence, and the next phase's focus. If handoff generation fails, `orxtr2` falls back to a deterministic handoff so the run can keep moving.

Non-plan phases read that handoff first, then use prior artifacts and structured results as evidence. To keep prompts compact, raw request text is kept for planning but omitted from later phases when a structured goal/tasks/done_when summary exists, handoff Goal sections are not repeated inside phase prompts, and AI handoff/router prompts summarize generated artifact bodies by filename and size instead of embedding full content. The latest `plan.md` still stays available to every downstream phase. Inspect and review phases may also receive narrowly scoped structured context, such as prior verification criteria or review issues, when it is needed for validation or fixing.

Inspect/review context includes unstaged diffs, staged diffs, and untracked-file summaries so router and verification phases see the same working-tree reality.

## Acceptance Defaults

For Go workspaces, the default acceptance heuristic is:

- always add `go test ./...`
- run `go build` with a temporary output directory so acceptance does not dirty the workspace
- prefer `./cmd/orxtr2` when `cmd/orxtr2` exists
- otherwise prefer the only `cmd/*` target when there is exactly one
- otherwise fall back to `./...`

`doctor` prints the heuristic reason so the default is auditable before the first run.

## Verification

Normal local verification:

```bash
make build
make test
make deps
make ci
```

Install the shared pre-push hook locally:

```bash
make hooks
```

Optional real Codex smoke path:

```bash
ORXTR2_E2E_CODEX=1 go test ./internal/app -run TestE2ECodexMiniFlow -count=1
```

That smoke test is opt-in, requires working Codex credentials, runs with `--worktree off` in a temp repo, and verifies the final task state, router output, file mutation, acceptance scope, inspect artifact generation, inspect prompt context injection, clean-review `inspect2` skipping, and JSON status/router surfaces.

Additional live CLI smoke checks that were exercised during the worktree hardening changes:

- `run --worktree auto` from a clean source repo completes in managed-worktree mode and keeps `.orxtr2/current` anchored to the source repo.
- rerunning `orxtr2 run` from a retained managed worktree still writes to the source repo's canonical store, and the next managed worktree is created as a sibling instead of nesting under the retained worktree.
- `run --worktree auto` hard-fails on dirty source trees, including staged and untracked changes.
- `run --worktree best_effort` falls back to `in_place` when `git worktree add` fails, records the fallback reason in `.orxtr2/current/worktree.json`, and still completes acceptance in the source repo execution root.
- Claude structured-output recovery was exercised against mixed verbose output and large single-line payloads so preflight and phase execution share the same parsing assumptions.

## Release

Tag-based GitHub releases are automated:

```bash
./scripts/release.sh v0.1.0
```

The script verifies the tree is clean, runs `make ci`, creates the tag, and pushes it. The GitHub release workflow then builds archives for `darwin` and `linux` on `amd64` and `arm64`, generates checksums, and publishes the release.

## Constraints

- no global config
- no mission history or resume flow
- no approval, promote, list, or report commands
- worktree metadata stays under `.orxtr2/current/`; the managed worktree itself is created outside the repo when possible
