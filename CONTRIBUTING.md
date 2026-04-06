# Contributing

## Development setup

```bash
git clone https://github.com/mssoftjp/orxtr2.git
cd orxtr2
make hooks
make build
./orxtr2 doctor
```

Requires Go 1.26+ and git.

## Build and test

```bash
make build        # build the local binary
make lint         # run golangci-lint with the CI config
make test         # run all tests
make cover        # run tests with coverage
make deps         # verify go.mod / go.sum stay clean after go mod tidy
make ci           # run the local pre-push verification set
```

Provider smoke tests require credentials and are opt-in:

```bash
ORXTR2_E2E_CODEX=1 go test ./internal/app -run TestE2ECodexMiniFlow -count=1
```

## Submitting changes

1. Fork and create a feature branch
2. Make your changes
3. Run `make ci` before pushing
4. Open a pull request and list the verification steps you ran

## Release flow

```bash
./scripts/release.sh v0.1.0
```

That script verifies the tree is clean, runs `make ci`, tags the commit, and pushes the tag so GitHub Actions can publish the release artifacts automatically.

## What not to commit

- `.orxtr/` or provider credentials
- generated run artifacts, coverage files, or local binaries
- AI tool state or local-only metadata
