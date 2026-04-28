# Changelog

## v0.2.0 - 2026-04-26

- Default all built-in agent phases to Codex `gpt-5.5` and remove Claude fallback defaults.
- Add a model catalog for provider/API-style model aliases, model families, and per-model effort validation.
- Validate provider/model family compatibility and unsupported effort values during config load and provider execution.
- Keep checked-in `.orxtr2` configs minimal so built-in defaults provide the phase catalog.

## v0.1.0 - 2026-04-25

- Initial public pipeline baseline for local CI, hooks, version metadata, and release checks.
