# tscommit

[![PkgGoDev](https://pkg.go.dev/badge/mod/github.com/thorsphere/tscommit)](https://pkg.go.dev/mod/github.com/thorsphere/tscommit)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/thorsphere/tscommit)
![GitHub release (latest by date)](https://img.shields.io/github/v/release/thorsphere/tscommit)
![GitHub Top Language](https://img.shields.io/github/languages/top/thorsphere/tscommit)
[![CodeFactor](https://www.codefactor.io/repository/github/thorsphere/tscommit/badge)](https://www.codefactor.io/repository/github/thorsphere/tscommit)
![OSS Lifecycle](https://img.shields.io/osslifecycle/thorsphere/tscommit)

---

Minimalist Go CLI tool for generating conventional git commit messages from staged diffs with AI.

---

Package `tscommit` generates conventional git commit messages from diffs
via a configured AI provider. It is a component-agnostic library: the AI
provider API key is read from the environment, and no state is persisted
locally. The non-interactive generation core (`Generator`) is reusable by
any service or workflow. The CLI calls the tscommit service and creates
the commit locally, automatically or after user confirmation.

---

## Features

- **Conventional Commits output**: strict `<type>(<scope>)[!]: <description>`
  headers (72-character limit, imperative mood, mandatory scope) with a
  72-column body explaining WHAT and WHY, and optional trailers such as
  `Refs #<issue>` or `BREAKING CHANGE:`.
- **Generation from diffs**: generates messages from unified diffs (the
  CLI feeds `git diff --staged -W`) and summarizes the dominant intent
  rather than listing files.
- **Self-correcting generation**: generated messages are validated against
  the format rules; invalid or truncated output is fed back to the model
  with corrective feedback and regenerated.
- **Structured AI envelopes & calibrated confidence**: decodes structured
  JSON responses (`findings` and `confidence`) via
  `tsaiclient.Client.CompleteJSON`, scores confidence against a four-tier
  diff-clarity rubric (`0%`–`100%`) returned in `Envelope.Confidence` and
  displayed in the interactive review prompt (omitted once edited), and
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

1. Read the staged diff and truncate it if needed.
2. Send the diff to `POST /commit/generate` with the service bearer token.
  The service calls the AI provider, validates the generated message, and
  returns the message and completion metadata.
3. Display the generated message and model confidence. If the unrounded
  confidence is at least 75%, create the git commit without prompting.
  Otherwise, ask the user to **commit**, **edit**, **regenerate**, or
  **cancel**. The same threshold applies to regenerated messages.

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
message, and be asked what to do:

```sh
Diff: 1420 chars | Model: google/gemini-3-flash-preview (n/a) | Tokens: 412 | Cost: $0.00031

feat(git): add staged-diff truncation

Large diffs can exceed the service request limit. Truncate before
sending so the request fits.

Confidence: 72%

Apply this commit? [Y/e/r/n] (Y=commit, e=edit, r=regenerate, n=cancel):
```

- commit: create the git commit with the shown message.
- edit: open the message in $EDITOR; the edited text is used as-is (and the AI summary and confidence lines are omitted on re-prompt).
- regenerate: ask the model for a fresh message and confidence score for the same diff.
- cancel: abort without committing.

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
| `TSCOMMIT_SERVICE_URL` | CLI | Base HTTPS URL of the deployed service (no path, query, or fragment). The CLI appends `/commit/generate`. |
| `TSCOMMIT_API_TOKEN` | CLI | Application bearer token. Use the same value as `API_TOKEN` on the deployed service. |
| `API_TOKEN` | Service | Application bearer token accepted by the service. |
| `OPENROUTER_API_KEY` | Service and direct library users | OpenRouter credential. Keep it out of the CLI environment. |
| `EDITOR` | no | Editor opened for the `edit` action (inherited from your shell/git setup). |
| `TSCOMMIT_LOG_LEVEL` | CLI | Set to `info` to log Git's commit summary. By default, the CLI only logs warnings and above. |

Generation defaults to a cap of 16,000 completion tokens, low reasoning
effort, and a 2-minute provider request timeout. Temperature is unset, so
the model or provider default applies.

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

### Cloud Run deployments

Pushes to `main` deploy to the Google Cloud staging project. Pushing a
version tag matching `v[0-9]*` (for example, `v1.0.3`) deploys the tagged
commit to the Google Cloud production project. Publishing a GitHub Release
for an existing tag does not trigger a deployment.

Configure the same `GOOGLE_*` variable names in the GitHub `staging` and
`production` environments, with each environment's own project and deployer
identity. Restrict `production` to release tags in GitHub and scope its
Google Cloud Workload Identity Federation access to the production environment.

To allow clients to connect without a Google identity token, set
`GOOGLE_CLOUD_RUN_ACCESS=public` in the corresponding GitHub environment.
The workflow passes it to `deploy.sh` as `CLOUD_RUN_ACCESS`, which requires
an explicit `public` or `private` value. Public deployments disable the Cloud Run
Invoker IAM check and fail if `/commit/healthz` does not return HTTP 200
without credentials. Ingress must allow requests from the GitHub runner.
`POST /commit/generate` still requires the application's `API_TOKEN`.
The CLI sends only this application token, not a Cloud Run IAM identity
token, so it requires an endpoint reachable without a separate IAM check.

---

## API reference

The root package exposes the non-interactive generation core as a library:

```go
// Config carries the AI provider settings for commit message generation:
// the model identifier and the reasoning effort level. The zero value is
// not usable; construct instances with NewConfig.
type Config struct {
    model           string // The model identifier passed to the AI provider.
    reasoningEffort string // The reasoning effort level passed to the AI provider.
}

// NewConfig returns a Config populated with the package defaults: the
// default model identifier and the default reasoning effort level.
func NewConfig() *Config

// WithModel sets the model identifier, trimmed of surrounding whitespace,
// and returns cfg.
func (cfg *Config) WithModel(model string) *Config

// WithReasoningEffort sets the reasoning effort level, trimmed of
// surrounding whitespace, and returns cfg.
func (cfg *Config) WithReasoningEffort(effort string) *Config

// Model returns the configured model identifier ("" when cfg is nil).
func (cfg *Config) Model() string

// ReasoningEffort returns the configured reasoning effort level ("" when
// cfg is nil).
func (cfg *Config) ReasoningEffort() string

// NewGenerator returns a Generator configured with cfg and the environment
// API key alongside a freshly minted sticky routing key. cfg must be
// non-nil; pass at least NewConfig().
func NewGenerator(cfg *Config) (*Generator, error)

// Generate returns one validated Conventional Commits message in the
// result's envelope, with usage summed across all generation attempts.
func (g *Generator) Generate(ctx context.Context, diff string) (tsaiclient.JSONResult, error)
```

Typical non-interactive use of the generation core (e.g. from a service
handler that has already bounded the request body size):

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
- Non-interactive callers must bound diff size before calling `Generate` (e.g. reject oversized request bodies with `400 Bad Request` in a service handler); `Generate` does not truncate.
- Only staged changes are considered — unstaged or untracked work is invisible to the generator.
- The CLI is interactive and expects a TTY for prompting and editing; it is not intended for unattended CI use.
- Only the OpenRouter provider is supported, via tsaiclient.
- Messages you edit yourself are intentionally not re-validated. Your text is authoritative.
- AI-generated output quality and self-reported confidence scores depend on the underlying model; envelope/schema violations fail immediately, while message-format and truncation violations are retried once with feedback before failing.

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
