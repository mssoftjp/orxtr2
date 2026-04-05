# Workspace rules

- Keep shell output small and bounded. Prefer `rg --files`, `rg -n`, `head`, and narrow `sed -n 'start,endp'` ranges.
- Never dump large files in full. Read only the specific line ranges you need.
- Avoid reading `.git/*`, `coverage.out`, `.DS_Store`, or other generated/noisy files unless absolutely necessary.
- Keep any single command output comfortably below 200 lines.
