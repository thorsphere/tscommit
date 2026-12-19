// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// Package tscommit generates conventional git commit messages from diffs
// via a configured AI provider. It is a component-agnostic library: the AI
// provider API key is read from the environment, and no state is persisted
// locally.
package tscommit

// Import packages
import (
	"context" // Import the context package for cancellation and deadlines.
	"strings" // Import the strings package for blank-diff validation.

	"github.com/thorsphere/tsaiclient" // Import the tsaiclient package for AI client interactions.
	"github.com/thorsphere/tserr"      // Import the tserr package for error reporting.
)

// Generator generates Conventional Commits messages from unified diffs via a
// configured AI client and a single sticky routing key so retries and
// regenerations land on the same provider endpoint and reuse the prompt cache.
// It holds no per-request state, so one instance may safely serve many calls.
// The zero value is not usable; construct instances with NewGenerator.
type Generator struct {
	client    *tsaiclient.Client // The configured AI client used for completions.
	sessionID string             // The sticky routing key shared across calls on this generator.
}

// NewGenerator returns a Generator configured with cfg and the environment
// API key alongside a freshly minted sticky routing key, or an error if cfg
// is nil, the AI provider is misconfigured, or the API key configuration is
// invalid. Both the model and reasoning effort in cfg must be nonempty.
func NewGenerator(cfg *Config) (*Generator, error) {
	// Return an error if cfg is nil instead of silently defaulting.
	if cfg == nil {
		return nil, tserr.Empty("config")
	}
	// Build the AI client; construction validates the provider and API key.
	client, err := newClient(cfg)
	// Return the error if the AI client cannot be built.
	if err != nil {
		return nil, err
	}
	// Mint one sticky routing key for the lifetime of the generator.
	sessionID := newSessionID()
	// Return the initialized generator and nil error to indicate success.
	return &Generator{
		client:    client,
		sessionID: sessionID,
	}, nil
}

// Generate returns a structured completion for diff using the generator's
// sticky routing key. The result contains one validated Conventional Commits
// message in Envelope.Findings, model confidence in [0, 1], the serving model
// identifier, the configured reasoning effort (not measured effort), and
// provider-reported usage and completion duration summed across all attempts.
// Completion duration excludes envelope decoding. Generate is purely
// non-interactive: it never prompts the user, touches the filesystem,
// invokes git, or wires HTTP handlers. Callers are responsible for bounding
// diff size before calling Generate (for example, truncating git output in the
// CLI or enforcing an HTTP request-body limit such as http.MaxBytesReader in a
// service handler to reject oversized diffs with 400 Bad Request). It returns
// a zero result and an error if g is nil or uninitialized, ctx is nil, diff
// is empty or whitespace-only, or generation or validation fails.
func (g *Generator) Generate(ctx context.Context, diff string) (tsaiclient.JSONResult, error) {
	// Return an error if the generator is nil.
	if g == nil {
		return tsaiclient.JSONResult{}, tserr.NilPtr()
	}
	// Return an error if the generator was not initialized via NewGenerator.
	if g.client == nil {
		return tsaiclient.JSONResult{}, tserr.Empty("AI client")
	}
	// Return an error if the context is nil.
	if ctx == nil {
		return tsaiclient.JSONResult{}, tserr.Empty("context")
	}
	// Return an error if the diff is empty or whitespace-only.
	if strings.TrimSpace(diff) == "" {
		return tsaiclient.JSONResult{}, tserr.Empty("diff")
	}
	// Generate and validate the commit message and its completion metadata
	// using the sticky session ID.
	return genMessage(ctx, g.client, diff, g.sessionID)
}
