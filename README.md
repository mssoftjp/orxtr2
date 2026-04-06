# orxtr2

`orxtr2` is a lightweight local CLI for codex-first workspace execution. It keeps the runtime contract simple: one request, one current run, one readable set of phase outputs.

## Standard Flow

The default catalog is a single-pass product flow:

- `plan`
- `implement`
- `review`
- `acceptance`

The router can still choose a retry when needed, but the standard path is deterministic and readable. Phase artifacts live under `.orxtr2/current/phases/` as `plan.md`, `implement.md`, `review.md`, and `acceptance.md`.

## Commands

```bash
go run ./cmd/orxtr2 init
go run ./cmd/orxtr2 doctor
go run ./cmd/orxtr2 run "README と CLI を整理して go test ./... を通す"
go run ./cmd/orxtr2 run -f request.md
go run ./cmd/orxtr2 show status
go run ./cmd/orxtr2 show detail
go run ./cmd/orxtr2 show phase implement
```

`doctor` reports the primary provider, the standard flow, worktree mode, and configured acceptance commands. `show` returns quiet `no current run...` messages until the first run has created `.orxtr2/current/`.

`show status` is intended to be polled while `run` is active. The status file is written before each phase starts, so a long `implement` or `review` step still exposes the current phase, step number, execution root, and worktree mode.

## Runtime Layout

```text
.orxtr2/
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
      01-plan/
      02-implement/
      03-review/
      04-acceptance/
    router/
      01.json
      latest.json
```

`config.json` is workspace-local and ignored by default. Generate it with `orxtr2 init` when you want to pin settings in your checkout. Runtime state under `.orxtr2/current/` is always generated and should not be committed.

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

That smoke test is opt-in, requires working codex credentials, and forces `gpt-5.4-mini` for compiler, router, and agent phases.

The default Go acceptance heuristic is intentionally small. If `./cmd/orxtr2` exists, the generated config uses `go build ./cmd/orxtr2`; otherwise it falls back to `go build ./...`.

## Constraints

- No global config.
- No mission history or resume flow.
- No approval/promote/list/report commands.
- Worktree metadata stays under `.orxtr2/current/`; the managed worktree itself is created outside the repo when possible.
