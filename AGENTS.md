# AGENTS.md

This file governs AI agents working in this repository. Read it before making changes. Where it conflicts with [CONTRIBUTING.md](CONTRIBUTING.md), its verification rules win.

## Repository layout

DevBox is a monorepo. Each component has its own toolchain and none affects the others:

| Component | Directory | Toolchain | Checks |
| --- | --- | --- | --- |
| CLI | `cli/` | Go 1.26+ | `go vet ./...` + `go test ./...` |
| Python SDK | `python-sdk/` | Python 3.10+ | `ruff` + `mypy` + `pytest` |
| JS / TS SDK | `js-sdk/` | Node.js 20.18.1+ | `npm run check` |
| Docs site | `docs/` | Node.js 24 | `npm run build` |

## Working principles

- **Think first.** State your assumptions and surface ambiguity. Ask instead of guessing; when a request has several readings, list the options and trade-offs. If a clearly simpler approach exists, say so.
- **Minimal diff.** Touch only what the task requires: no drive-by refactors, renames, or reformatting. Leave unrelated dead code alone and mention it at most.
- **No speculative design.** Skip abstraction layers, factories, and "just in case" config for one-off needs. If 50 clear lines can replace 200, rewrite them.
- **Verifiable goals.** Define success up front (e.g. reproduce with a test, then fix, then make the test pass), run tests, build, or type checks after each change, and report done only once they pass.

## Verification rules (mandatory)

### Never log in while verifying

**Do not log in, open the login page, or launch a browser while verifying. Opening the login page is not a verification step and never counts as success.**

- Do not run `devbox auth login`. Without `--api-key` it opens a browser, waits for the DevStation callback, and stores credentials — that is exactly why login pages keep popping up during verification.
- Do not run `devbox auth logout`, do not touch `~/.huawei/devbox/config.json` or the `DEVBOX` entry in the system keyring, and do not consume the user's API key quota.
- Do not trigger a login, scan a QR code, or enter credentials "to check that login works". Unit tests cover that flow; the browser launch is stubbed to a no-op in tests (see `openBrowser` in `cli/internal/auth/login.go`).
- If a login page, browser window, or authorization prompt appears, stop immediately and report it to the user.
- `devbox auth status` exits 0 even when logged out; judge by the output text (`Logged in` appears only when actually logged in).

### Offline checks by default

After a change, run only the minimal offline checks relevant to it (no real credentials, no browser), and list the commands you ran with their results in your hand-off:

```bash
# CLI: gofmt output must be empty; skip golangci-lint if not installed and say so
(cd cli && gofmt -l <changed .go files>)
(cd cli && go vet ./... && go test ./... && golangci-lint run)
# Python SDK
(cd python-sdk && ruff check . && ruff format --check . && mypy && pytest)
# JS / TS SDK
(cd js-sdk && npm run check)
# Docs
(cd docs && npm run build)
```

> Do not run `make check` or `gofmt -w .`: the `fmt` target rewrites generated files and line endings, producing a large diff unrelated to your change. `process.pb.go` and `process.connect.go` under `api/grpc/process/` are generated and checked out with CRLF, so `gofmt -l .` flags them; ignore that.

### Real end-to-end runs need explicit approval

`python-sdk/examples/validate_full.py`, `npm run validate`, and `devbox sbx ...` create real cloud sandboxes and hit live services. **They do not run by default.** Run them only when the user explicitly asks for end-to-end or live-service verification and has supplied credentials in the environment (the CLI reads `HW_DEVBOX_API_KEY`, the SDKs read `DEVBOX_API_KEY`). Never fill in credentials or perform a login on the user's behalf; check afterwards that test sandboxes were cleaned up. If credentials are missing or invalid, stop and tell the user — do not fall back to browser login.

## Code and commits

- UTF-8 without BOM, LF line endings, trailing newline at end of file (see `.gitattributes`).
- New public API needs tests; public API changes must update type declarations, examples, and docs.
- Format only your own changes: `ruff format` for Python, `npm run format` for JS, `gofmt -w <file>` for Go. Never format a whole directory.
- User-facing docs and error messages stay in Chinese, matching the zh/en entry pairs in `cli/internal/i18n`.
- Commits follow Conventional Commits: `<type>(<scope>): <subject>`, scope one of `python` / `js` / `cli` / `docs` / `ci`. PRs target `dev` (`main` merges only in the maintainers' release window); describe the commands you ran and their results, and name the mode for end-to-end runs (`basic` / `lifecycle` / `full`).
- Never put real API keys, tokens, or user data in code, tests, examples, docs, or commit messages.
