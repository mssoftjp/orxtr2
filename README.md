# orxtr2

[![CI](https://github.com/mssoftjp/orxtr2/actions/workflows/ci.yml/badge.svg)](https://github.com/mssoftjp/orxtr2/actions/workflows/ci.yml)

`orxtr2` is a local CLI orchestrator for letting AI agents work through a
workspace change from request to verification.

It is intentionally small: one request, one active run per workspace, a readable
phase flow, and all runtime artifacts kept under `.orxtr2/current/`. The goal is
not to hide what the agent did, but to make it easy to inspect, retry, and judge
whether the result is actually good enough to trust.

## What It Does

Use `orxtr2` when you want an agent to take a vague or concrete request such as
"improve this CLI", "make this small app", or "review and fix the security
issues", then move through planning, implementation, inspection, review, fixes,
and acceptance checks.

The default flow is:

```text
plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance
```

In practice this means:

- `plan` turns your request into a concrete checklist.
- `implement` makes the change.
- `check` verifies the implementation against the checklist.
- `inspect` fills obvious gaps before deeper review.
- `review` looks for correctness, completeness, regressions, and risks.
- `fix` addresses review findings.
- `inspect2` checks the post-fix state when fixes were needed.
- `acceptance` runs configured local shell commands such as tests and builds.

The router mostly follows deterministic rules. A model-based router is reserved
for edge cases where the fixed policy is not enough.

## Relationship To orxtr

`orxtr2` is not intended to be a smaller clone of `orxtr`. It is a narrower
execution loop.

If `orxtr` is the broader mission-management layer, `orxtr2` is the local tool
for one request at a time: make the change, keep the process visible, run the
checks, and leave enough evidence for a human to decide whether the result is
trustworthy.

## Requirements

- Go 1.26+
- git
- Unix-like platform for `orxtr2 run`
- `codex` CLI for the default runtime
- Optional: `claude` CLI

The default `plan` and `review` phases prefer Claude Opus 4.6 and fall back to
Codex when Claude is unavailable. Other default agent phases use Codex.

## Installation

### From release archive

```bash
base="https://github.com/mssoftjp/orxtr2/releases/latest/download"
curl -L -O "$base/checksums.txt"
archive="$(awk '/darwin_arm64\.tar\.gz$/ {print $2; exit}' checksums.txt)"
curl -L -O "$base/$archive"
shasum -a 256 -c checksums.txt --ignore-missing
tar -xzf "$archive"
mkdir -p "$HOME/.local/bin"
install -m 0755 "${archive%.tar.gz}" "$HOME/.local/bin/orxtr2"
orxtr2 version
```

Make sure `$HOME/.local/bin` is on your `PATH`:

```bash
export PATH="$HOME/.local/bin:$PATH"
```

### From source

```bash
git clone https://github.com/mssoftjp/orxtr2.git
cd orxtr2
make install
orxtr2 version
```

## Quick Start

Build the local binary:

```bash
make build
```

Initialize a workspace:

```bash
./orxtr2 init
```

Check that providers, config, worktree policy, and acceptance commands look
healthy:

```bash
./orxtr2 doctor
```

Run a task:

```bash
./orxtr2 run "README と CLI の説明を最新化する"
```

Inspect the result:

```bash
./orxtr2 show status
./orxtr2 show phase review
./orxtr2 show lessons
```

Install to `~/.local/bin` if you want `orxtr2` on your `PATH`:

```bash
make install
```

You can also run without building:

```bash
go run ./cmd/orxtr2 init
go run ./cmd/orxtr2 doctor
go run ./cmd/orxtr2 run -f request.md
```

## A Good First Request

Inline requests are fine:

```bash
./orxtr2 run "Fix the failing tests and keep the change minimal."
```

For anything important, a request file is easier to review:

```bash
./orxtr2 run -f request.md
```

Suggested request format:

```markdown
# Goal

Make the CLI easier to use for first-time users.

# Tasks

- Rewrite README.md from a user perspective.
- Keep command examples accurate.
- Explain how to inspect results and judge quality.

# Done when

- The README has a clear quick start.
- The runtime artifacts and safety model are documented.
- The verification commands still match the Makefile and CLI.

# Constraints

- Do not change CLI behavior.
- Keep wording direct and practical.
```

The parser accepts structured Markdown headings, plain labels, and Japanese
labels. Examples include:

- `Goal:`, `Tasks:`, `Done when:`, `Constraints:`
- `Forbidden actions:`, `Allowed assumptions:`
- `目的:`, `やること:`, `終わり:`, `禁止:`, `前提:`, `メモ:`

If the request is fuzzy, `orxtr2` asks the compiler model to normalize it into a
goal, tasks, and done criteria. If that compiler pass is unavailable, the run
continues with a conservative fallback and records the fallback in
`.orxtr2/current/detail.json`.

## Commands

Main commands:

```bash
orxtr2 init
orxtr2 doctor
orxtr2 run "request text"
orxtr2 show status
orxtr2 version
```

Machine-readable health and status:

```bash
orxtr2 doctor --json
orxtr2 show status --json
orxtr2 show router --json
orxtr2 show trace --json
orxtr2 show health --json
```

Run options:

```bash
orxtr2 run -f request.md
orxtr2 run --provider codex "force all agent phases onto codex"
orxtr2 run --worktree off "run directly in the source checkout"
orxtr2 run --worktree best_effort "try a worktree, but fall back in place"
orxtr2 run --input-context previous.json "continue with prior context"
orxtr2 run --output-context next.json "write context for a later run"
```

Show options:

```bash
orxtr2 show status
orxtr2 show detail
orxtr2 show trace
orxtr2 show lessons
orxtr2 show config
orxtr2 show router
orxtr2 show health
orxtr2 show phase plan
orxtr2 show phase implement
orxtr2 show phase review
```

Exit codes from `run`:

| Code | Meaning |
| --- | --- |
| `0` | The task completed with `task_state=done`. Check the quality gate before trusting it fully. |
| `1` | Unknown or failed state. |
| `2` | The run ended with `needs_input`. |
| `3` | The run ended with `blocked`. |
| `4` | The run hit a retryable runtime error. |

## Reading A Run

Start with:

```bash
orxtr2 show status
```

Important fields:

- `state`: whether the run is `running`, `interrupted`, or `finished`.
- `task_state`: the model-facing result, usually `done`, `blocked`, or
  `needs_input`.
- `quality`: the deterministic quality gate.
- `phase`: current or final phase progress.
- `summary`: the latest run summary.
- `trace`: path to the event log.

The quality gate is deliberately stricter than `task_state`.

| Quality | Meaning |
| --- | --- |
| `done_verified` | Done criteria existed, acceptance passed, and no quality risks remained. |
| `done_unverified` | The run completed, but evidence or acceptance coverage was weak. |
| `done_with_risks` | The run completed with risks, open items, low confidence, or runtime fallbacks. |
| `not_done` | The run did not reach a completed outcome. |

Plain `orxtr2 run` output also prints `quality gate:` warnings when a completion
is weak or risky, so the CLI does not silently present every `done` as equally
trustworthy.

Useful follow-up commands:

```bash
orxtr2 show phase plan
orxtr2 show phase check
orxtr2 show phase review
orxtr2 show trace
orxtr2 show health
```

`show phase <name>` prints the latest artifact directory for that phase. Open the
files in that directory when you want the prompt, structured model output, and
human-readable phase artifact.

## Runtime Artifacts

A typical run writes:

```text
.orxtr2/
  config.json
  config.sample.json
  current -> runs/run-20260425T120000-abcd
  runs/
    run-20260425T120000-abcd/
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
        05-review/
          prompt.md
          result.json
          review.md
        ...
      router/
        01.json
        latest.json
  run.lock
```

`current` points at the latest run. Older run directories are kept so you can
inspect what happened after the fact.

Key files:

- `request.md`: raw request text.
- `detail.json`: normalized goal, tasks, constraints, and done criteria.
- `status.json`: current run status.
- `trace.jsonl`: compact event log for phase starts, completions, router
  decisions, prompt sizes, and quality-gate outcomes.
- `lessons.md`: deterministic notes for next-run hints, risks, open items, and
  recurring issues.
- `context/handoff.md`: compact bridge from one phase to the next.
- `phases/*/prompt.md`: exact prompt sent to the provider.
- `phases/*/result.json`: structured phase result.
- `phases/*/<phase>.md`: human-readable phase artifact.

Runtime artifacts under `.orxtr2/runs/` use private permissions by default:
directories are `0700`, and files are `0600`. Exported run-context files use the
same private defaults because prompts, requests, traces, and handoffs can contain
sensitive workspace context.

## Worktree Modes

By default, `orxtr2` tries to run in an isolated managed git worktree.

```bash
orxtr2 run --worktree auto "make the change"
```

`auto` is fail-closed:

- The source checkout must be clean before the run starts.
- Tracked, staged, and untracked changes stop the run.
- If the managed worktree cannot be prepared, the run stops instead of mutating
  the source checkout.

Use `off` when you explicitly want to run in place:

```bash
orxtr2 run --worktree off "make the change here"
```

Use `best_effort` when you prefer isolation but can accept an in-place fallback:

```bash
orxtr2 run --worktree best_effort "try to finish even if worktree setup fails"
```

When worktree mode is enabled, `.orxtr2/runs/` remains anchored in the source
repo. The managed worktree receives a thin `.orxtr2/` mirror with symlinks back
to the source store, so `show status` and `show phase` continue to read the same
canonical run artifacts.

Managed worktrees are retained after a run for inspection and cleaned up
best-effort at the start of the next run.

## Configuration

Workspace config lives at:

```text
.orxtr2/config.json
```

Create it with:

```bash
orxtr2 init
```

Overwrite an existing config intentionally:

```bash
orxtr2 init -f
```

If you want a checked-in fallback template, use:

```text
.orxtr2/config.sample.json
```

When `config.json` is absent and `config.sample.json` exists, `orxtr2` uses the
sample as the workspace config. When both files are absent, it uses the built-in
default config.

Minimal shape. Missing phases are filled from the built-in defaults:

```json
{
  "version": 1,
  "default_provider": "codex",
  "compiler": {"provider": "codex", "model": "gpt-5.5", "effort": "high"},
  "router": {"provider": "codex", "model": "gpt-5.5", "effort": "high"},
  "worktree": {"enabled": true, "branch_prefix": "orxtr2/"},
  "acceptance": {"commands": ["go test ./..."]},
  "phases": []
}
```

In normal use, let `orxtr2 init` write the full phase catalog and edit from
there.

Common customizations:

- Change `acceptance.commands` to match your project.
- Change phase models or efforts.
- Add `timeout_seconds` to phases that should not run indefinitely.
- Set `worktree.enabled` to `false` if this workspace should always run in
  place.
- Add `.orxtr2/profile.md` for workspace-specific guidance.
- Add `AGENTS.md` for repo conventions already used by other agents.

`profile.md` and `AGENTS.md` are included in prompts with truncation so local
guidance helps without letting old context grow unbounded.

## Default Providers

Default phase policy:

| Phase | Kind | Default | Fallback |
| --- | --- | --- | --- |
| `plan` | agent / inspect | `codex gpt-5.5 high` | none |
| `implement` | agent / mutate | `codex gpt-5.5 medium` | none |
| `check` | agent / inspect | `codex gpt-5.5 low` | none |
| `inspect` | agent / mutate | `codex gpt-5.5 low` | none |
| `review` | agent / inspect | `codex gpt-5.5 medium` | none |
| `fix` | agent / mutate | `codex gpt-5.5 low` | none |
| `inspect2` | agent / mutate | `codex gpt-5.5 low` | none |
| `acceptance` | command | configured shell commands | none |

Force all agent phases onto one provider for a run:

```bash
orxtr2 run --provider codex "do the task using Codex only"
```

Model names may use provider or API-style prefixes. `orxtr2` normalizes these
before invoking the provider CLI:

```text
gpt-5.5
openai/gpt-5.5
codex:gpt-5.5
anthropic/claude-opus-4-6
claude:claude-opus-4-6
```

Effort values are validated per model. For example, GPT models accept
`low`, `medium`, `high`, and `xhigh`; Claude Opus 4.6 accepts `low`,
`medium`, `high`, and `max`; Claude Opus 4.7 accepts all five.

`doctor` shows provider health and which provider each phase will use:

```bash
orxtr2 doctor
```

## Acceptance Checks

Acceptance commands are local shell commands from `.orxtr2/config.json`.

For Go workspaces, the default heuristic is:

- run `go test ./...`
- run `go build` with a temporary output directory so acceptance does not dirty
  the workspace
- prefer `./cmd/orxtr2` when `cmd/orxtr2` exists
- otherwise prefer the only `cmd/*` target when there is exactly one
- otherwise fall back to `./...`

`doctor` prints the detected acceptance commands and the heuristic reason.

Because acceptance commands run through the local shell, treat `.orxtr2/config.json`
as trusted project configuration. Review it before running `orxtr2` in an
untrusted workspace.

## Security And Trust Boundaries

`orxtr2` is designed for local, inspectable automation. It is not a hard sandbox.

What it does:

- Runs one active job per workspace using `.orxtr2/run.lock`.
- Keeps run artifacts private by default.
- Uses fixed provider command invocations rather than shell-building provider
  commands.
- Validates generated artifact names before writing phase artifacts.
- Records phase prompts, results, handoffs, traces, and diagnostics for audit.
- Makes phase capability policy visible in config and prompts.

What it does not do:

- It does not enforce phase capability policy as an OS sandbox.
- It does not make untrusted acceptance commands safe.
- It does not guarantee generated code is correct just because `task_state` is
  `done`.

Practical guidance:

- Run `orxtr2 doctor` before the first run in a workspace.
- Prefer `--worktree auto` for real work.
- Read `show status` and the quality gate before trusting a result.
- Review `.orxtr2/config.json` before running tasks in an unfamiliar repo.
- Keep secrets out of requests when possible, even though runtime artifacts are
  private by default.

## Troubleshooting

Provider is unavailable:

```bash
orxtr2 doctor
```

Look for `provider[...]` lines and the suggested next action. If Claude is not
available, default `plan` and `review` phases can fall back to Codex.

Run stopped because the source tree is dirty:

```bash
git status --short
```

Commit, stash, or remove unrelated changes, then rerun. If you intentionally
want to run in place, use `--worktree off`.

Run failed before returning structured output:

```bash
orxtr2 show status
orxtr2 show trace
orxtr2 show health
```

Provider failures may also write:

```text
.orxtr2/current/phases/<nn>-<phase>/diagnostic.json
```

Quality says `done_unverified`:

- Check whether `acceptance.commands` are empty or too weak.
- Inspect `orxtr2 show phase check` and `orxtr2 show phase review`.
- Add clearer `Done when` criteria to the next request.

Router output looks surprising:

```bash
orxtr2 show router --json
orxtr2 show trace --json
```

`show router` explains the latest decision. `trace` shows the phase sequence and
whether deterministic policy or model routing was used.

Config is invalid:

```bash
orxtr2 doctor --json
```

The JSON output includes the config source and a compact diagnostic.

## Development

Run the same verification sequence that GitHub CI uses:

```bash
make ci
```

`make ci` runs lint, build, tests, module-file cleanliness checks, and a release
archive smoke build. Individual checks are still available when you want a
smaller loop:

```bash
make lint
make build
make test
make deps
make release-smoke
```

Install the shared git hooks:

```bash
make hooks
```

The hooks run `make ci` on commit and push so local commits exercise the same
pipeline as GitHub. For an intentional emergency bypass, set
`ORXTR2_SKIP_HOOKS=1` for that one command.

Install or update local CI tools:

```bash
make tools
```

Optional real Codex smoke test:

```bash
ORXTR2_E2E_CODEX=1 go test ./internal/app -run TestE2ECodexMiniFlow -count=1
```

That smoke test requires working Codex credentials and runs in a temporary repo.
It verifies the final task state, router output, file mutation, acceptance
scope, inspect artifact generation, inspect prompt context injection,
clean-review `inspect2` skipping, and JSON status/router surfaces.

## Release

Version and release metadata are managed through `VERSION`, `CHANGELOG.md`, and
build-time metadata embedded by `scripts/build.sh`.

Check release readiness locally:

```bash
make release-check
orxtr2 version
orxtr2 version --json
```

Tag-based GitHub releases are automated:

```bash
./scripts/release.sh v0.1.0
```

The script checks that the tree is clean, verifies the tag against `VERSION` and
`CHANGELOG.md`, runs `make ci`, creates the tag, and pushes it. The GitHub
release workflow rebuilds and tests from the tag, builds archives for
`darwin/arm64`, `linux/amd64`, and `linux/arm64`, generates checksums, and
publishes the release.

Useful GitHub CLI checks:

```bash
gh run list --workflow ci.yml --limit 5
gh run list --workflow release.yml --limit 5
gh run watch
gh release view --web
```

## Current Scope

`orxtr2` deliberately keeps the product surface narrow:

- no global config
- no mission history database
- no long-term resume manager
- no approval, promote, list, or report command family
- one active run per workspace

Those constraints keep the runtime easy to inspect. The intended workflow is:
make one request, let the phases run, inspect the artifacts, then decide whether
to keep iterating, commit the result, or discard it.
