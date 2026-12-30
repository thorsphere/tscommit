# tscommit

[![PkgGoDev](https://pkg.go.dev/badge/mod/github.com/thorsphere/tscommit)](https://pkg.go.dev/mod/github.com/thorsphere/tscommit)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/thorsphere/tscommit)
![GitHub release (latest by date)](https://img.shields.io/github/v/release/thorsphere/tscommit)
![GitHub Top Language](https://img.shields.io/github/languages/top/thorsphere/tscommit)
[![CodeFactor](https://www.codefactor.io/repository/github/thorsphere/tscommit/badge)](https://www.codefactor.io/repository/github/thorsphere/tscommit)
![OSS Lifecycle](https://img.shields.io/osslifecycle/thorsphere/tscommit)

---

Generate conventional git commit messages from staged diffs with AI, via a
Go library, Cloud Run API service, interactive CLI, or browser frontend.

---

Package `tscommit` generates conventional git commit messages from diffs
via a configured AI provider. It is a component-agnostic library: the AI
provider API key is read from the environment, and no state is persisted
locally. The non-interactive generation core (`Generator`) is reusable by
any service or workflow. The CLI calls the tscommit service and creates
the commit locally, automatically or after user confirmation. A separate web
frontend provides a browser interface for generating and copying messages.

---

## Features

- **Conventional Commits output**: strict `<type>(<scope>)[!]: <description>`
  headers (72-character limit, imperative mood, mandatory scope) with a
  72-column body explaining WHAT and WHY, and optional trailers such as
  `Refs #<issue>` or `BREAKING CHANGE:`.
- **Generation from diffs**: generates messages from unified diffs (the
  CLI feeds `git diff --staged -W`) and summarizes the dominant intent
  rather than listing files.
- **Self-correcting generation**: malformed JSON, commit-format violations,
  and truncated output can trigger one regeneration with corrective feedback.
- **Structured AI envelopes & calibrated confidence**: decodes structured
  JSON responses (`findings` and `confidence`) via
  `tsaiclient.Client.CompleteJSON`, scores confidence against a four-tier
  diff-clarity rubric (`0%`–`100%`) returned in `Envelope.Confidence` and
  displayed in the CLI output (omitted once edited), and
  strips any stray markdown fences or wrapper quotes from the message.
- **Completion metadata for metering**: `tsaiclient.JSONResult` reports the
  serving `Model` and `Usage` across all generation attempts, including
  provider-reported token counts and cost in USD.
- **Confidence-based auto-commit**: generated messages with confidence of
  75% or higher are committed without confirmation. Below 75%, accept,
  edit in `$EDITOR`, regenerate, or cancel. User-edited messages still
  require confirmation and are never re-validated.
- **Breaking-change awareness**: prominent warning when the message
  carries a Conventional Commits breaking-change marker.
- **Large-diff handling**: the CLI caps staged diffs at 100,000 runes and
  truncates further if needed to fit the service's 128 KiB JSON request
  limit. Truncated diffs carry an explicit marker. Non-interactive callers
  bound diff size themselves before calling `Generate`.
- **Prompt-cache friendly**: a sticky session ID per generator helps
  requests reuse the provider endpoint and prompt cache.
- **Graceful cancellation**: Ctrl-C or SIGTERM aborts cleanly at any step.
- **Library-friendly**: use `tscommit.Generator` for non-interactive
  generation.

---

## How It Works

1. List the staged files (`git diff --staged --name-only -z`).
2. For each staged file, one by one:
   - Read that file's staged diff (`git diff --staged -W -- <path>`) and
     truncate it if needed.
   - Send the diff to `POST /commit/generate` with the service bearer
     token. The service calls the AI provider, validates the generated
     message, and returns the message and completion metadata.
   - Display the file progress header (`[i/N] <path>`), the generated
     message, and model confidence. If the unrounded confidence is at
     least 75%, create the git commit for that file without prompting.
     Otherwise, ask the user to **commit**, **edit**, **regenerate**, or
     **cancel** (canceling stops the run; earlier files stay committed).
     The same threshold applies to regenerated messages.

---

## Getting Started

Requires Go 1.27 or later, git, and the URL and bearer token for a running
tscommit service. The CLI does not require an OpenRouter API key.

There is no prebuilt binary; the CLI lives in `cmd/cli` and is built
from source.

Clone the repository and build the CLI:

```sh
git clone https://github.com/thorsphere/tscommit.git
cd tscommit
go build -o tscommit ./cmd/cli
```

Or run it directly without building:

```sh
go run ./cmd/cli
```

Set the deployed service URL and its application bearer token via the
environment before running the CLI:

```sh
export TSCOMMIT_SERVICE_URL=https://your-service.run.app
export TSCOMMIT_API_TOKEN=your-service-token
```

Stage your changes in the repository you want to commit in, then run the
binary (`./tscommit`, or `tscommit` if you put it on your `PATH`):

```sh
git add -A
./tscommit
```

Below 75% confidence, you will see the generation summary and the generated
message, and be asked what to do. Elapsed time is rounded to at most one
fractional digit:

```sh
Diff: 1420 chars | Model: google/gemini-4-hydrogen (low) | Tokens: 412 | Cost: $0.00031 | Elapsed: 2.4s

feat(git): add staged-diff truncation

Large diffs can exceed the service request limit. Truncate before
sending so the request fits.

Confidence: 72%

Apply this commit? [Y/e/r/n] (Y=commit, e=edit, r=regenerate, n=cancel):
```

- `Y` (`commit`): create the git commit with the shown message.
- `e` (`edit`): open the message in `$EDITOR`; the edited text is used as-is (and the AI summary and confidence lines are omitted on re-prompt).
- `r` (`regenerate`): ask the model for a fresh message and confidence score for the same diff.
- `n` (`cancel`): abort without committing.

### Browser frontend

Open `/` on the running web frontend in your browser. Unauthenticated requests
redirect to `/id/login`, which signs you in through Pocket ID using
Authorization Code Flow with PKCE (`S256`). Access is controlled by Pocket
ID's Allowed User Groups on the configured OIDC client. Once signed in, paste
the output of `git diff --staged -W` and click **Generate message** — no
manual bearer token entry is required.
The statistics strip above the message shows the diff character count,
serving model, total tokens, USD cost, and elapsed completion time when
available. The pill beside the model shows the configured reasoning effort,
not what the provider used. Missing model or effort appears as `n/a`.
Zero-cost models whose IDs end in `:free` display `Free`. The browser counts
the diff as submitted; it does not truncate it.
A color-coded confidence bar shows a percentage and a text label (Very low,
Low, Moderate, or High). The score reflects how clearly the diff conveys
intent, not whether the message is correct.
Review the message before copying it into your Git workflow; the browser
does not create a commit. If the encoded request exceeds 128 KiB, send a
smaller diff. Use **Sign out** to clear the session cookie and navigate to
`/signed-out`, where you can sign back in via `/id/login`.

The browser sends same-origin requests with its signed session cookie to
`POST /commit/generate` on `cmd/web`. `cmd/web` validates the session and
CSRF headers (`Sec-Fetch-Site` / `Origin`), injects `API_TOKEN` server-side,
and forwards the request to `cmd/srv`, which calls the configured AI provider.
No CORS configuration is needed. `OPENROUTER_API_KEY` remains strictly on
`cmd/srv`, and neither `API_TOKEN` nor OIDC secrets are ever exposed to the
browser. Use HTTPS remotely (required; loopback HTTP is allowed only for local
development) and remove secrets from the diff before submitting it.

For local use, configure a Pocket ID confidential client with PKCE enabled and
callback URL `http://localhost:8080/id/callback`, then start both services in
separate terminals:

```sh
# API terminal
PORT=8081 API_TOKEN=local-dev-token OPENROUTER_API_KEY=your-key MODEL=google/gemini-helium REASONING_EFFORT=low go run ./cmd/srv

# Frontend terminal
PORT=8080 \
TSCOMMIT_SERVICE_URL=http://127.0.0.1:8081 \
API_TOKEN=local-dev-token \
OIDC_ISSUER_URL=https://id.example.com \
OIDC_CLIENT_ID=your-pocketid-client-id \
OIDC_CLIENT_SECRET=your-pocketid-client-secret \
OIDC_REDIRECT_URL=http://localhost:8080/id/callback \
OIDC_SESSION_SECRET="$(openssl rand -base64 32)" \
go run ./cmd/web
```

Open <http://localhost:8080>.

### Confidence Score Rubric

The model scores its confidence (`0.0`–`1.0`, displayed as `0%`–`100%`) against the staged diff:

| Score | Meaning |
| :--- | :--- |
| **85%–100%** | Small, self-contained diff with one unambiguous intent and explicit `WHY` in comments, tests, or error messages. |
| **65%–84%** | Clear `WHAT`, but `WHY`/motivation is inferred from code context or several related files are touched. |
| **40%–64%** | Large or multi-concern diff, ambiguous scope/type, missing context, or uncertain breaking-change impact. |
| **0%–39%** | Truncated diff (`... (truncated)`), generated/opaque changes, or intent is mostly guesswork. |

---

## Configuration

All configuration comes from environment variables; there are no config
files.


| Variable | Required | Description |
| :--- | :--- | :--- |
| `TSCOMMIT_SERVICE_URL` | CLI and frontend | Base HTTPS URL of the deployed API (no path, query, or fragment). Both append `/commit/generate`. The frontend also accepts loopback HTTP (`localhost`, `127.0.0.1`, `::1`) for local development. |
| `TSCOMMIT_API_TOKEN` | CLI | Application bearer token. Use the same value as `API_TOKEN` on the deployed service. |
| `API_TOKEN` | Service and frontend | Application bearer token accepted by `cmd/srv` and injected server-side by `cmd/web` when proxying `POST /commit/generate`. |
| `OPENROUTER_API_KEY` | Service and direct library users | OpenRouter credential. Keep it out of the CLI and frontend environments. |
| `OIDC_ISSUER_URL` | Frontend | Exact Pocket ID issuer URL (HTTPS required; loopback HTTP allowed locally; no credentials, query, or fragment). |
| `OIDC_CLIENT_ID` | Frontend | Client ID of the Pocket ID confidential OIDC client. |
| `OIDC_CLIENT_SECRET` | Frontend | Client secret of the Pocket ID confidential OIDC client (mounted from `tscommit_web_pocketid_client_secret`). |
| `OIDC_REDIRECT_URL` | Frontend | Registered callback URL (`<web-origin>/id/callback`). |
| `OIDC_SESSION_SECRET` | Frontend | Secret of at least 32 bytes used to derive AES-256-GCM transaction and HMAC-SHA256 session cookie keys (mounted from `tscommit_web_pocketid_session_secret`). |
| `OIDC_HTTP_TIMEOUT_SECONDS` | no (Frontend) | Total timeout budget in seconds (`1`–`300`) for outbound OIDC discovery, JWKS, and token exchange requests. Defaults to `30`. Discovery and JWKS automatically retry transient failures (`5xx`, network/timeout errors) with exponential backoff (`1s` → `2s` → `4s`, capped at `5s`) until the budget is exhausted. |
| `OIDC_COOKIE_PREFIX` | no (Frontend) | Prefix for the login transaction and session cookie names (`1`–`32` ASCII letters, digits, underscores, or hyphens; must not start with `__Host-` or `__Secure-`). Defaults to `tsoidc`. |
| `MODEL` | Service | OpenRouter model identifier. Direct library users can set this variable or call `WithModel`. |
| `REASONING_EFFORT` | Service | Explicit reasoning effort (for example, `low` or `none`). Direct library users can set this variable or call `WithReasoningEffort`. |
| `PORT` | Service and frontend | TCP port bound by `cmd/srv` and `cmd/web` (provided by Cloud Run; set explicitly for local runs). |
| `EDITOR` | no | Editor opened for the `edit` action (inherited from your shell/git setup). |
| `TSCOMMIT_LOG_LEVEL` | no (CLI) | Set to `info` to log Git's commit summary. By default, the CLI only logs warnings and above. |

There is no default model or reasoning effort. The API fails to start if
either setting is unset or blank. Generation uses a cap of 16,000 completion
tokens and a 2-minute per-attempt provider request timeout (`DefaultTimeout`;
`MaxGenerateDuration` is 4 minutes across up to 2 attempts). Temperature is
unset, so the model or provider default applies.

### Generation response

On success, `POST /commit/generate` returns `tsaiclient.JSONResult` as
JSON, the same type returned by `Generator.Generate`. `Envelope.findings` contains
exactly one validated commit message, and `Envelope.confidence` describes
that finding. `ReasoningEffort` is the effort configured for the request,
not what the provider actually used. The CLI shows it next to the serving
model, or shows `n/a` when the field is empty or absent. `Usage` sums
provider-reported prompt, completion, reasoning, and total tokens, plus
cost in USD, across all attempts for that request,
including attempts rejected for invalid format or truncation. Failed requests
use the HTTP error response, not a result with usage.

`Elapsed` is the sum of completion durations in nanoseconds across all
attempts for the request, including retries. It excludes envelope decoding
and is not the end-to-end request time. The CLI and browser display it in
human-readable units and omit it when the service does not report it.

### Cloud Run deployments

Pushes to `main` deploy to the Google Cloud staging project. Pushing a
version tag matching `v[0-9]*` (for example, `v1.0.3`) deploys the tagged
commit to the Google Cloud production project. Publishing a GitHub Release
for an existing tag does not trigger a deployment.

Configure the same `GOOGLE_*` variable names in the GitHub `staging` and
`production` environments, with each environment's own project and deployer
identity. Restrict `production` to release tags in GitHub and scope its
Google Cloud Workload Identity Federation access to the production environment.

Before deploying, set `MODEL` and `REASONING_EFFORT` directly on each Cloud
Run API service (staging and production). In the Cloud Run console, use
**Edit & deploy new revision → Variables & Secrets** (or set them when
creating the service). Do not add these settings to GitHub Actions. Automated
API deployments preserve the service's existing runtime environment variables.

To allow clients to connect without a Google identity token, set
`GOOGLE_CLOUD_RUN_ACCESS=public` in the corresponding GitHub environment.
The workflow passes it to `deploy.sh` for both services as `CLOUD_RUN_ACCESS`,
which requires an explicit `public` or `private` value. Public deployments
disable the Cloud Run Invoker IAM check and fail if the API's
`/commit/healthz` or the frontend's `/web/healthz` does not return HTTP 200
without credentials. Ingress must allow requests from the GitHub runner.
`POST /commit/generate` still requires the application's `API_TOKEN`.
The CLI and frontend forward only the application token, not a Cloud Run IAM
identity token, so they re (`staging` and `production`), set:

- `GOOGLE_SERVICE_NAME_WEB` to a Cloud Run service name distinct from `GOOGLE_SERVICE_NAME`.
- `GOOGLE_RUNTIME_SERVICE_ACCOUNT_WEB` to a separate runtime service account, and grant the deployer permission to act as it (`roles/iam.serviceAccountUser`).
- `OIDC_ISSUER_URL` to the exact Pocket ID issuer URL.
- `OIDC_CLIENT_ID` to the Pocket ID client ID.
- `OIDC_REDIRECT_URL` to `<web-origin>/id/callback`.

In GCP Secret Manager for each environment, create:

- `tscommit_web_pocketid_client_secret` containing the Pocket ID confidential client secret.
- `tscommit_web_pocketid_session_secret` containing at least 32 random bytes (for example, `openssl rand -base64 32`).

Grant `GOOGLE_RUNTIME_SERVICE_ACCOUNT_WEB` `roles/secretmanager.secretAccessor`
on `tscommit_api_token`, `tscommit_web_pocketid_client_secret`, and
`tscommit_web_pocketid_session_secret`. Do **not** grant it access to
`tscommit_openrouter_api_key`.

In Pocket ID, configure a confidential OIDC client with PKCE enabled, callback
URL `<web-origin>/id/callback`, and Allowed User Groups restricting who may
sign in.

The workflow deploys `cmd/srv` first, then deploys `cmd/web` with the API's
Cloud Run URL as `TSCOMMIT_SERVICE_URL`. Both services reuse the project,
region, and deployer identity. Set `GOOGLE_ARTIFACT_REPOSITORY` to share one
Artifact Registry repository; otherwise, each deployment uses a repository
named after its service, so provision both repositories.

Open the frontend service URL, not the API URL. The frontend's `/web/healthz`
probe stays unauthenticated and does not contact the API. Use this path on
Cloud Run because Google's frontend can intercept the bare `/healthz` path.
Use `public` for browser-based generation: with `private`, the frontend does
not send the Google identity token that Cloud Run would require on the API

Open the frontend service URL, not the API URL. The frontend's `/web/healthz`
probe does not contact the API. Use this path on Cloud Run because Google's
frontend can intercept the bare `/healthz` path. Use `public` for
browser-based generation: with `private`, the frontend does not send the
Google identity token that Cloud Run would require on the API request.

---

## API reference

The root package exposes the non-interactive generation core as a library:

```go
const (
    // DefaultTimeout is the per-attempt AI provider request timeout.
    DefaultTimeout = 2 * time.Minute
    // MaxGenerateDuration is the worst-case wall-clock budget for a single
    // Generate call across all retry attempts.
    MaxGenerateDuration = maxGenAttempts * DefaultTimeout
)

// Config carries the AI provider settings used for commit message
// generation. Each instance provides the model identifier and the reasoning
// effort level forwarded to the AI provider. The zero value is not usable
// directly; construct instances with NewConfig.
type Config struct {
    model           string // The model identifier passed to the AI provider.
    reasoningEffort string // The reasoning effort level passed to the AI provider.
}

// NewConfig returns a Config populated from MODEL and
// REASONING_EFFORT, with surrounding whitespace trimmed. Missing or
// blank settings remain empty and must be set before calling NewGenerator.
func NewConfig() *Config

// WithModel sets the model identifier to model, trimmed of leading and
// trailing whitespace, and returns cfg. It is a no-op returning nil when cfg
// is nil.
func (cfg *Config) WithModel(model string) *Config

// WithReasoningEffort sets the reasoning effort level to effort, trimmed of
// leading and trailing whitespace, and returns cfg. An empty effort clears
// the level and prevents generator construction. It is a no-op returning nil
// when cfg is nil.
func (cfg *Config) WithReasoningEffort(effort string) *Config

// Model returns the configured model identifier, or an empty string when cfg
// is nil.
func (cfg *Config) Model() string

// ReasoningEffort returns the configured reasoning effort level, or an
// empty string when cfg is nil.
func (cfg *Config) ReasoningEffort() string

// NewGenerator returns a Generator configured with cfg and the environment
// API key alongside a freshly minted sticky routing key, or an error if cfg
// is nil, the AI provider is misconfigured, or the API key configuration is
// invalid. Both the model and reasoning effort in cfg must be nonempty.
func NewGenerator(cfg *Config) (*Generator, error)

// Generate returns one validated Conventional Commits message in the
// result's envelope, with usage summed across all generation attempts.
func (g *Generator) Generate(ctx context.Context, diff string) (tsaiclient.JSONResult, error)
```

Typical non-interactive use of the generation core (e.g. from a service
handler that has already bounded the request body size), with
`OPENROUTER_API_KEY`, `MODEL`, and `REASONING_EFFORT` set:

```go
package main

import (
    "context"
    "fmt"

    "github.com/thorsphere/tscommit"
)

func main() {
    gen, err := tscommit.NewGenerator(tscommit.NewConfig())
    if err != nil {
        panic(err)
    }
    result, err := gen.Generate(context.Background(), diff)
    if err != nil {
        panic(err)
    }
    fmt.Println(result.Envelope.Findings[0])
}
```

See the [Go Package Documentation](https://pkg.go.dev/github.com/thorsphere/tscommit) for the complete reference.

---

## Known Limitations

- The CLI truncates diffs beyond 100,000 runes or the service's 128 KiB JSON request limit. Hunks beyond the truncation marker are not described.
- Non-interactive callers must bound diff size before calling `Generate` (for example, `cmd/srv` rejects request bodies over 128 KiB with `413 Payload Too Large`); `Generate` does not truncate.
- Only staged changes are considered — unstaged or untracked work is invisible to the generator.
- The CLI is interactive and expects a TTY for prompting and editing; it is not intended for unattended CI use.
- Only the OpenRouter provider is supported, via `tsaiclient`.
- Messages you edit yourself are intentionally not re-validated. Your text is authoritative.
- AI-generated output quality and self-reported confidence scores depend on
  the underlying model. Malformed completion JSON, message-format violations,
  and truncation share one retry with feedback. Provider errors and other
  envelope violations fail immediately.

---

## Documentation & Resources

- [Go Package Documentation](https://pkg.go.dev/github.com/thorsphere/tscommit): Complete API reference
- [Open Source Insights](https://deps.dev/go/github.com%2Fthorsphere%2Ftscommit): Dependency analysis

---

## ⚖️ License & Commercial Usage

Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)

This project is publicly available under the [PolyForm Noncommercial License 1.0.0](LICENSE.md) (`PolyForm-Noncommercial-1.0.0`). That license permits noncommercial purposes and certain uses by qualifying organizations. If your intended use is not permitted by the public license, contact thorsphere for a separate license.

### 💼 Commercial Licensing & Inquiries

To purchase a commercial license or discuss custom terms, please reach out directly:

- 📩 **Contact:** business at thorsphere dot com
- 💬 **Response Time:** Usually within a couple of business days.

*Please include your company name and a brief overview of your use case so I can provide the right licensing details.*
