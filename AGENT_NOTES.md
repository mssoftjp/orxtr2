# Agent Design Notes

This note captures implementation ideas from surveying larger agent systems such as Hermes Agent, OpenClaw, OpenFang, and OpenCrow. The goal is not to turn `orxtr2` into an always-on agent OS. The useful direction is a small, auditable, learning-oriented orchestrator.

## Ideas Worth Carrying Forward

- Deterministic quality gate: keep `task_state=done` for compatibility, but explain whether completion is verified, unverified, or risky.
- Trace log: write `.orxtr2/current/trace.jsonl` so each run has a compact timeline of phases, routing, fallbacks, and quality decisions. Implemented as a JSONL run artifact.
- Workspace profile: optionally load a short repo-local instruction file such as `.orxtr2/profile.md` or `AGENTS.md` into prompts with size limits. Implemented as prompt context.
- Lessons extraction: after a run, extract small reusable lessons about acceptance commands, repo quirks, recurring review issues, and successful fix patterns. Implemented as a deterministic `lessons.md` run artifact.
- Capability policy: make phase-level capabilities explicit, even if the first version only records them rather than enforcing them. Implemented in phase config and prompts.
- Prompt economy: prefer layered, task-relevant context over restating the whole run. Keep raw user text in the planning phase, pass later phases the structured goal/tasks/done_when plus a compact handoff, omit large artifact bodies from AI handoff/router prompts, keep runtime artifacts out of git-derived context, and trace prompt byte sizes so regressions are visible.
- Runtime privacy: treat `.orxtr2/runs/` as sensitive because it stores requests, prompts, traces, handoffs, and model outputs. Use private permissions for runtime directories and files.
- Loop guard: detect repeated review issues, unchanged retries, and repeated acceptance failures before the run spends all phase budget. Implemented as a warning/trace signal for repeated phase outcomes.
- State health check: validate `status.json`, `detail.json`, `handoff.md`, `router/latest.json`, and phase result files for corruption or mismatches. Implemented as `orxtr2 show health`.

## Things To Avoid For Now

- Always-on gateway processes.
- Messaging platform integrations.
- Skill marketplaces or automatic third-party code execution.
- Vector database dependency for normal operation.
- General multi-agent operating-system scope.

## Preferred Shape

`orxtr2` should stay a short-lived local CLI with retained artifacts, deterministic routing, managed worktrees, and auditable quality. The next useful direction is:

1. Trace what happened.
2. Explain how trustworthy the result is.
3. Extract small lessons for the next run.
4. Add policy and loop guards only where the evidence shows repeated failure.
