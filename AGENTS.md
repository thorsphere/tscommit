# Engineering & AI Collaboration Guidelines

This repository is developed using AI-assisted engineering with strict human oversight. A high bar for stability, extensive test coverage, and code hardening is maintained.

---

## 🎯 Architecture & Intent
- **Context:** Minimal, highly encapsulated Go package. The root package is a
  component-agnostic library; all binaries live under `cmd/`.
- **Layout:** Component-specific logic lives in `internal/` packages; binaries
  under `cmd/` are thin entry points. Current mapping: `cmd/srv` (Cloud Run
  API) → `internal/srv` (HTTP server); `cmd/web` (Cloud Run frontend) →
  `internal/web` (browser UI and API forwarding) + `github.com/thorsphere/lpsrv`
  (HTTP server lifecycle, baseline security headers, same-origin CSRF
  protection, and service origin validation) + `github.com/thorsphere/tsweb`
  (shared web shell and document security headers) +
  `github.com/thorsphere/tsoidc` (Pocket ID OIDC authentication and stateless
  cookies); `cmd/cli` (CLI helper) → `internal/cli` (interactive workflow) +
  `internal/git` (git subprocess layer); `internal/api` holds the HTTP contract
  shared by `internal/srv`, `internal/web`, and `internal/cli`. The root
  package stays component-agnostic.
- **Evolution:** Packages in this organization typically end up as a Google
  Cloud Run microservice, sometimes accompanied by a CLI helper that calls
  the service over its API.
- **Frameworks:** Pure Go standard library and thorsphere packages (keep dependencies to an absolute minimum).
- **Configuration:** Strictly twelve-factor app principles via environment variables (`os.Getenv` / `lpsrv.RequireEnv`).

## 🤖 AI Agent Instructions
When generating code, refactoring, or planning tasks, you MUST adhere to these technical constraints:

### 1. Components & Google Cloud Run Constraints
Every binary under `cmd/` is exactly one of two component types. Identify
which component you are touching before writing code. The constraints
differ, and rules for one MUST NOT be applied to the other. One `main` package per directory under `cmd/` rather than adding a second main to the same directory.

**a) Cloud Run service**
- **Port Binding:** The HTTP server MUST read and bind to the `$PORT` environment variable.
- **Health Checks:** The server MUST answer HTTP requests on `$PORT` (Cloud Run
  container health checks: `/commit/healthz` for `cmd/srv`, `/web/healthz` for
  `cmd/web`; `deploy.sh` probes these paths).
- **Statelessness:** No local file persistence. All state is per-request or
  delegated to managed GCP services.
- **Graceful Shutdown:** On SIGTERM (instance shutdown), stop accepting new
  requests and drain in-fligI provider keys (e.g. `OPENROUTER_API_KEY`) are
  injected via environment variables and MUST remain strictly server-side on
  `cmd/srv`. The web frontend (`cmd/web`) authenticates users via Pocket ID
  OIDC (`OIDC_CLIENT_SECRET`, `OIDC_SESSION_SECRET`) and holds `API_TOKEN`
  server-side to authenticate outbound `POST /commit/generate` requests to
  `cmd/srv`; it MUST never receive provider keys and MUST never expose any
  secret or token to the browserforwards
  the user's token to the API and never persists it in browser storage.
- **Web assets:** `internal/web` serves static HTML/CSS/JS embedded via
  `//go:embed` with a strict same-origin CSP and no external frontend build
  toolchain.

**b) CLI helper**
- **Interactive:** Runs on a developer machine with a TTY, opens `$EDITOR` for user-edited input, and shells out to local binaries when the workflow requires it (e.g. `git`).
- **No HTTP server:** NEVER bind a port or add an HTTP server to the CLI —
  outbound API calls only.
- **Statelessness:** No config files, caches, or local persistence;
  configuration comes exclusively from environment variables.
- **Service client:** The CLI calls the Cloud Run API over HTTPS
  (`TSCOMMIT_SERVICE_URL` and `TSCOMMIT_API_TOKEN`) instead of talking to
  third-party AI providers directly.

**c) Shared library (root package)**
- Must stay component-agnostic: no component-specific behavior, no HTTP
  server wiring, no interactive CLI (prompting, editor handling), no git
  subprocess execution, and no `main` imports. HTTP wiring lives in
  `internal/srv` and `internal/web`, the shared HTTP contract in
  `internal/api`, the interactive workflow in `internal/cli`, and git
  execution in `internal/git`, not in the root package.

### 2. Quality & Hardening Standards
- **Testing:** Every new feature or package function requires table-driven Unit
  Tests. Target >85% coverage. Error-presence assertions use
  `tserr.NilFailed`/`tserr.NilExpected`/`tserr.Empty`; value mismatches use
  `tserr.EqualStr` for strings and plain `t.Errorf` for composite values. The
  side-effecting seam implementations (the real process execution, real HTTP
  round-trip) are excluded from the coverage target: they are never run by unit
  tests, so their statements cannot be covered.
- **Error Handling:** Explicit, idiomatic Go error handling. Do not panic. Wrap errors contextually where appropriate. Use the `tserr` package for error handling.
- **Code Formatting:** Use `gofmt` to format Go code.
- **Logging:** Service components: structured JSON logging to stdout (GCP Cloud Logging compatible) via `tslog`. CLI: human-readable output; `tslog` for diagnostics.

### 3. Coding Style (match the existing codebase exactly)
- **File header:** Start every `.go` file with the thorsphere copyright notice
  and `SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0`. Follow the
  header in [`generate.go`](generate.go), including its reference to `LICENSE.md`.
- **Imports:** Precede the import block with `// Import packages` and annotate
  every import inline, e.g. `"strings" // Import the strings package for string manipulation.`
- **Comments:** Doc comment on every declaration — functions (exported
  and unexported), types, and package-level vars/consts. Narrate defensive
  steps inline: `// If the user cancels, return an error.`,
  `// Return no error to indicate success.`
- **Atomic lines:** Comment every code line that carries behavior of its
  own (a call, assignment, branch, or return). Scaffolding lines (braces,
  bare closures) may go without; const-block members each carry their own
  trailing comment.
- **Structs:** Doc comment above every struct declaration, and a purpose
  comment appended to every field line, e.g.
  `Model string // The model identifier for the request.`
- **Consts, vars, and types:** Doc comments open with a complete sentence
  naming the symbol. A type's doc comment states what each instance
  represents or provides; document the zero value's meaning when it is
  not obvious. Grouped consts or vars carry one doc comment for the
  group plus a short end-of-line comment per member; ungrouped
  declarations carry a full doc comment. Typed constants may lean on the
  type's doc comment instead of a group comment. Vars follow the const
  conventions.
- **Function doc comments:** Begin with the function name and state the
  contract, not the implementation: what the function returns, or — for
  functions called for side effects — what it does. Refer to named
  parameters and results directly by name, without backquotes. Name
  results in the signature only when the comment must distinguish
  multiple results; otherwise omit them. Use idiomatic openers:
  "returns" for value-plus-error functions, "reports whether" for
  booleans. A comment that merely restates the function name or narrates
  implementation steps does not satisfy this rule — narration belongs on
  the atomic lines inside the body.
- **Errors:** Check every returned error. Never panic. Wrap with the
  appropriate `tserr` constructor.
- **Tests:** External test package `<pkg>_test`. Bridge unexported
  functions via `export_test.go`. Unit tests must NOT depend on external
  binaries or remote services — tests must pass in any environment (CI,
  Cloud Build). Route every external invocation (process execution, HTTP
  calls, filesystem access) through a package-level seam (a function
  variable) and swap it in tests via a `Set<Name>` helper in
  `export_test.go`. Tests that mutate a global seam must not use
  `t.Parallel()`. Each package seams its own external calls:
  `export_test.go` bridges are visible only to that package's own tests,
  so downstream tests must fake at their own seam boundary (e.g.
  `internal/cli` swaps `generateMessage`/`stagedDiff`/`commit`, never
  `tscommit.SetCompleteChat`).

### 4. Commands
- Build: `go build ./...` — Test: `go test ./...` — Coverage: `go test -cover ./...` — Vet: `go vet ./...`
- Format check: `gofmt -l .` (must output nothing)
- Toolchain: latest Go toolchain (per `go.mod`)

### 5. Changes and Commit Messages
- Prefer compatibility for exported signatures and observable behavior. In AI-assisted reviews, recommend intentional breaking changes when the benefit justifies the migration cost. Clearly label each as a breaking change in the review response, explain why it is worth making, and state what consumers must do to migrate.
- Update affected definitions, tests, fixtures, Go documentation, and
  [README examples](README.md) together.
- When a format or contract is defined in multiple coupled places, a change MUST be
  applied to all of them in the same commit, never one side alone.
- Commits in this repository follow strict Conventional Commits:
  `<type>(<scope>)[!]: <imperative description>` with a header ≤72 characters,
  description at least 3 characters with no trailing period, a body wrapped at
  72 characters explaining WHAT and WHY, and a `BREAKING CHANGE:` footer when
  consumers must adapt.
- **Scope is mandatory:** Every commit header MUST include a parenthesized
  scope — never omit `(<scope>)`.

### 6. Deliberate Design Decisions — do NOT "fix" these
- User-edited commit messages are intentionally NOT re-validated; after the
  user edits, their text is authoritative. `validateMessage` shapes AI
  output only.
- Header length is measured in characters (runes in Go), not bytes
  (git/commitlint convention).
- Trailing newlines are ignored during validation (git convention).
- The commit format is intentionally specified in two places: the AI
  prompt (`prompt_ai.go`) and the validator (`validate.go`). Do not
  "deduplicate" them — the prompt is prose for the model, the validator
  is code. Format changes must update both, plus `validate_test.go`.

---

## 🛠️ Human Review & Hardening Process
*Every line of code generated by AI agents undergoes a mandatory human review, hardening loop, and optimization pass before being submitted to the repository. The review loop applies to the internal AI-assisted process; external contribution policy is governed by [CONTRIBUTING.md](CONTRIBUTING.md).*
