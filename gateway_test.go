// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package tscommit_test

// Import packages
import (
	"context"       // Import the context package for context handling.
	"encoding/json" // Import the json package for real decoder error fixtures.
	"errors"        // Import the errors package for error handling.
	"fmt"           // Import the fmt package for formatting quoted values in failures.
	"math"          // Import the math package for NaN and infinity test values.
	"slices"        // Import the slices package for comparing findings.
	"strings"       // Import the strings package for string handling.
	"testing"       // Import the testing package for unit tests.
	"time"          // Import the time package for completion duration fixtures.

	"github.com/thorsphere/tsaiclient" // Import the tsaiclient package for AI client interactions.
	"github.com/thorsphere/tscommit"   // Import the tscommit package under test.
	"github.com/thorsphere/tserr"      // Import the tserr package for error reporting.
)

// equalResult reports whether two results have identical fields, including nil findings.
func equalResult(got, want tsaiclient.JSONResult) bool {
	// Compare the comparable fields and then the findings slice.
	return got.Model == want.Model && got.ReasoningEffort == want.ReasoningEffort && got.Truncated == want.Truncated && got.Usage == want.Usage && got.Elapsed == want.Elapsed &&
		got.Envelope.Confidence == want.Envelope.Confidence &&
		(got.Envelope.Findings == nil) == (want.Envelope.Findings == nil) &&
		slices.Equal(got.Envelope.Findings, want.Envelope.Findings)
}

// expectedResult returns a fixture for a successful generation with one finding.
func expectedResult(text string, confidence float64, model string, usage tsaiclient.Usage) tsaiclient.JSONResult {
	// Construct the expected result with the supplied finding and usage.
	return tsaiclient.JSONResult{Envelope: tsaiclient.Envelope{Findings: []string{text}, Confidence: confidence}, Model: model, Usage: usage}
}

// TestGenMessage tests genMessage: first-attempt acceptance, wrapper
// cleaning, retry with validation feedback, retry with truncation feedback,
// retry after a JSON syntax error, exhaustion, and non-retryable failures.
func TestGenMessage(t *testing.T) {
	// Reproduce the model's double-escaped quote failure with Go's JSON decoder.
	var envelope tsaiclient.Envelope
	syntaxErr := json.Unmarshal([]byte(`{"findings":["Remove the \\"en\\" locale"],"confidence":0.75}`), &envelope)
	// Stop if the fixture no longer produces a decoder error.
	if syntaxErr == nil {
		t.Fatal(tserr.NilFailed("decode malformed JSON"))
	}
	// Mirror the operation wrapper and metadata returned by tsaiclient.CompleteJSON.
	malformed := chatTurn{
		err: tserr.Op(&tserr.OpArgs{Op: "decode envelope", Fn: "OpenRouter", Err: syntaxErr}),
		res: tsaiclient.JSONResult{Model: "m1", Usage: tsaiclient.Usage{PromptTokens: 10, CompletionTokens: 5, ReasoningTokens: 2, TotalTokens: 15, Cost: 0.125}, Elapsed: 600 * time.Millisecond},
	}
	// Capture a syntax error unrelated to escaping: a missing comma between fields.
	missingCommaErr := json.Unmarshal([]byte(`{"findings":["fix(locale): remove override"] "confidence":0.75}`), &envelope)
	// Stop if the fixture no longer produces a decoder error.
	if missingCommaErr == nil {
		t.Fatal(tserr.NilFailed("decode JSON with a missing comma"))
	}
	// Capture the distinct decoder error for a valid JSON object with incorrect field types.
	typeErr := json.Unmarshal([]byte(`{"findings":"text","confidence":0.75}`), &envelope)
	// Stop if the fixture no longer produces a type error.
	if typeErr == nil {
		t.Fatal(tserr.NilFailed("decode JSON with wrong field types"))
	}
	// Define the test cases.
	cases := []struct {
		name        string                // The scenario name.
		script      []chatTurn            // The scripted provider turns.
		want        tsaiclient.JSONResult // The expected structured result.
		wantErr     bool                  // Whether an error is expected.
		wantErrText string                // Text the error must contain.
		wantCalls   int                   // The expected number of provider calls.
		wantJSONFix bool                  // Whether the retry prompt must request valid JSON.
	}{
		{
			name:      "valid on first attempt",
			script:    []chatTurn{okTurn("feat(login): add login", 0.92)},
			want:      expectedResult("feat(login): add login", 0.92, "", tsaiclient.Usage{}),
			wantCalls: 1,
		},
		{
			name:      "wrapper formatting cleaned",
			script:    []chatTurn{okTurn("\"feat(login): add login\"", 0.85)},
			want:      expectedResult("feat(login): add login", 0.85, "", tsaiclient.Usage{}),
			wantCalls: 1,
		},
		{
			name:      "unreported metadata stays zero",
			script:    []chatTurn{okTurnMeta("feat(login): add login", 0.75, "", 0, 0)},
			want:      expectedResult("feat(login): add login", 0.75, "", tsaiclient.Usage{}),
			wantCalls: 1,
		},
		{
			name: "first-attempt metadata propagated",
			script: []chatTurn{{res: tsaiclient.JSONResult{
				Envelope:        tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.9},
				Model:           "google/gemini-4-hydrogen",
				ReasoningEffort: "low",
				Usage:           tsaiclient.Usage{PromptTokens: 3, CompletionTokens: 5, ReasoningTokens: 2, TotalTokens: 120, Cost: 0.125},
				Elapsed:         2 * time.Second,
			}}},
			want: tsaiclient.JSONResult{
				Envelope:        tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.9},
				Model:           "google/gemini-4-hydrogen",
				ReasoningEffort: "low",
				Usage:           tsaiclient.Usage{PromptTokens: 3, CompletionTokens: 5, ReasoningTokens: 2, TotalTokens: 120, Cost: 0.125},
				Elapsed:         2 * time.Second,
			},
			wantCalls: 1,
		},
		{
			name:      "zero confidence boundary accepted",
			script:    []chatTurn{okTurn("feat(login): add login", 0)},
			want:      expectedResult("feat(login): add login", 0, "", tsaiclient.Usage{}),
			wantCalls: 1,
		},
		{
			name:      "max confidence boundary accepted",
			script:    []chatTurn{okTurn("feat(login): add login", 1.0)},
			want:      expectedResult("feat(login): add login", 1.0, "", tsaiclient.Usage{}),
			wantCalls: 1,
		},
		{
			name: "retry after validation failure",
			script: []chatTurn{
				okTurn("wip(login): x", 0.4),
				okTurn("feat(login): add login", 0.95),
			},
			want:      expectedResult("feat(login): add login", 0.95, "", tsaiclient.Usage{}),
			wantCalls: 2,
		},
		{
			name: "retry accumulates metadata across validation failure",
			script: []chatTurn{
				{res: tsaiclient.JSONResult{
					Envelope: tsaiclient.Envelope{Findings: []string{"wip(login): x"}, Confidence: 0.4},
					Model:    "google/gemini-4-hydrogen",
					Usage:    tsaiclient.Usage{PromptTokens: 100, CompletionTokens: 20, ReasoningTokens: 12, TotalTokens: 120, Cost: 0.125},
					Elapsed:  400 * time.Millisecond,
				}},
				{res: tsaiclient.JSONResult{
					Envelope: tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.95},
					Model:    "google/gemini-4-hydrogen-001",
					Usage:    tsaiclient.Usage{PromptTokens: 110, CompletionTokens: 40, ReasoningTokens: 18, TotalTokens: 150, Cost: 0.25},
					Elapsed:  2 * time.Second,
				}},
			},
			want: tsaiclient.JSONResult{
				Envelope: tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.95},
				Model:    "google/gemini-4-hydrogen-001",
				Usage:    tsaiclient.Usage{PromptTokens: 210, CompletionTokens: 60, ReasoningTokens: 30, TotalTokens: 270, Cost: 0.375},
				Elapsed:  2400 * time.Millisecond,
			},
			wantCalls: 2,
		},
		{
			name:   "retry after malformed JSON keeps failed attempt metadata",
			script: []chatTurn{malformed, okTurnMeta(`fix(locale): remove "en" override`, 0.9, "", 20, 0.25)},
			want: tsaiclient.JSONResult{
				Envelope: tsaiclient.Envelope{Findings: []string{`fix(locale): remove "en" override`}, Confidence: 0.9},
				Model:    "m1",
				Usage:    tsaiclient.Usage{PromptTokens: 10, CompletionTokens: 5, ReasoningTokens: 2, TotalTokens: 35, Cost: 0.375},
				Elapsed:  600 * time.Millisecond,
			},
			wantCalls:   2,
			wantJSONFix: true,
		},
		{
			name: "retry after a missing JSON comma",
			script: []chatTurn{
				{err: tserr.Op(&tserr.OpArgs{Op: "decode envelope", Fn: "OpenRouter", Err: missingCommaErr})},
				okTurn("fix(locale): remove override", 0.9),
			},
			want:        expectedResult("fix(locale): remove override", 0.9, "", tsaiclient.Usage{}),
			wantCalls:   2,
			wantJSONFix: true,
		},
		{
			name:        "malformed JSON exhausts the retry budget",
			script:      []chatTurn{malformed, malformed},
			wantErr:     true,
			wantErrText: "invalid character 'e' after array element",
			wantCalls:   2,
			wantJSONFix: true,
		},
		{
			name:        "JSON retry shares the commit format retry budget",
			script:      []chatTurn{okTurn("wip(login): x", 0.4), malformed},
			wantErr:     true,
			wantErrText: "decode envelope",
			wantCalls:   2,
		},
		{
			name: "retry after truncation",
			script: []chatTurn{
				{res: tsaiclient.JSONResult{
					Envelope:  tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.8},
					Truncated: true,
				}},
				okTurn("feat(login): add login", 0.9),
			},
			want:      expectedResult("feat(login): add login", 0.9, "", tsaiclient.Usage{}),
			wantCalls: 2,
		},
		{
			name: "retry accumulates metadata across truncation",
			script: []chatTurn{
				{res: tsaiclient.JSONResult{
					Envelope:  tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.8},
					Model:     "m1",
					Truncated: true,
					Usage:     tsaiclient.Usage{TotalTokens: 100, Cost: 0.125},
					Elapsed:   time.Second,
				}},
				okTurnMeta("feat(login): add login", 0.9, "m1", 200, 0.25),
			},
			want: tsaiclient.JSONResult{
				Envelope: tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.9},
				Model:    "m1",
				Usage:    tsaiclient.Usage{TotalTokens: 300, Cost: 0.375},
				Elapsed:  time.Second,
			},
			wantCalls: 2,
		},
		{
			name: "model falls back to latest non-empty across retry",
			script: []chatTurn{
				okTurnMeta("wip(login): x", 0.4, "m1", 10, 0.125),
				okTurnMeta("feat(login): add login", 0.95, "", 20, 0.25),
			},
			want:      expectedResult("feat(login): add login", 0.95, "m1", tsaiclient.Usage{TotalTokens: 30, Cost: 0.375}),
			wantCalls: 2,
		},
		{
			name: "invalid on both attempts",
			script: []chatTurn{
				okTurnMeta("wip(login): x", 0.5, "m1", 10, 0.125),
				okTurnMeta("wip(login): y", 0.5, "m2", 20, 0.25),
			},
			wantErr:     true,
			wantErrText: "generate message",
			wantCalls:   2,
		},
		{
			name: "truncated on both attempts",
			script: []chatTurn{
				{res: tsaiclient.JSONResult{
					Envelope:  tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.8},
					Model:     "m1",
					Truncated: true,
					Usage:     tsaiclient.Usage{TotalTokens: 10, Cost: 0.125},
				}},
				{res: tsaiclient.JSONResult{
					Envelope:  tsaiclient.Envelope{Findings: []string{"feat(login): add login"}, Confidence: 0.8},
					Model:     "m2",
					Truncated: true,
					Usage:     tsaiclient.Usage{TotalTokens: 20, Cost: 0.25},
				}},
			},
			wantErr:     true,
			wantErrText: "output was truncated by the token limit",
			wantCalls:   2,
		},
		{
			name:        "empty findings is not retried",
			script:      []chatTurn{{res: tsaiclient.JSONResult{Envelope: tsaiclient.Envelope{Confidence: 0.9}}}},
			wantErr:     true,
			wantErrText: "AI client commit message",
			wantCalls:   1,
		},
		{
			name: "multiple findings is not retried",
			script: []chatTurn{{res: tsaiclient.JSONResult{
				Envelope: tsaiclient.Envelope{Findings: []string{"feat(a): one", "feat(b): two"}, Confidence: 0.9},
			}}},
			wantErr:     true,
			wantErrText: "AI client findings count",
			wantCalls:   1,
		},
		{
			name:        "negative confidence is not retried",
			script:      []chatTurn{okTurn("feat(login): add login", -0.1)},
			wantErr:     true,
			wantErrText: "AI client confidence",
			wantCalls:   1,
		},
		{
			name:        "confidence above 1 is not retried",
			script:      []chatTurn{okTurn("feat(login): add login", 1.1)},
			wantErr:     true,
			wantErrText: "AI client confidence",
			wantCalls:   1,
		},
		{
			name:        "NaN confidence is not retried",
			script:      []chatTurn{okTurn("feat(login): add login", math.NaN())},
			wantErr:     true,
			wantErrText: "AI client confidence",
			wantCalls:   1,
		},
		{
			name:        "empty after cleaning is not retried",
			script:      []chatTurn{okTurn("   ", 0.9)},
			wantErr:     true,
			wantErrText: "AI client commit message",
			wantCalls:   1,
		},
		{
			name:        "untyped decode failure is not retried",
			script:      []chatTurn{{err: errors.New("decode envelope failed: invalid character")}},
			wantErr:     true,
			wantErrText: "decode envelope",
			wantCalls:   1,
		},
		{
			name:        "wrong JSON field type is not retried",
			script:      []chatTurn{{err: tserr.Op(&tserr.OpArgs{Op: "decode envelope", Fn: "OpenRouter", Err: typeErr})}},
			wantErr:     true,
			wantErrText: "cannot unmarshal",
			wantCalls:   1,
		},
		{
			name:        "malformed provider response is not retried",
			script:      []chatTurn{{err: tserr.Op(&tserr.OpArgs{Op: "unmarshal response", Fn: "OpenRouter", Err: syntaxErr})}},
			wantErr:     true,
			wantErrText: "unmarshal response",
			wantCalls:   1,
		},
	}
	// Run the test cases.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Create a fake provider with the scripted turns.
			fake := &fakeChat{script: tc.script}
			// Swap the completion seam for the duration of the test.
			useFakeChat(t, fake)
			// Generate the message; the nil client is never reached because
			// the seam intercepts the only call site.
			got, err := tscommit.GenMessage(context.Background(), nil, "diff --git a/x b/x", "session-42")
			// Fail if an expected error is missing.
			if tc.wantErr && err == nil {
				t.Error(tserr.NilFailed("genMessage"))
			}
			// Fail if an unexpected error is present.
			if !tc.wantErr && err != nil {
				t.Error(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "genMessage", Err: err}))
			}
			// Compare the result, including the zero value expected on failure.
			if !equalResult(got, tc.want) {
				t.Errorf("genMessage = %+v, want %+v", got, tc.want)
			}
			// If the provider call count is wrong, fail the test.
			if fake.calls != tc.wantCalls {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "completeChat calls", Actual: fmt.Sprintf("%v", fake.calls), Want: fmt.Sprintf("%v", tc.wantCalls)}))
			}
			// If the diagnostic text is missing from the error, fail the test.
			if tc.wantErrText != "" && err != nil && !strings.Contains(err.Error(), tc.wantErrText) {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "genMessage error text", Actual: err.Error(), Want: tc.wantErrText}))
			}
			// Check what is sent on each attempt, including any retry feedback.
			for i, req := range fake.reqs {
				// Reject a request without the original diff or session ID.
				if !strings.Contains(req, "diff --git a/x b/x") || sessionIDFrom(t, req) != "session-42" {
					t.Errorf("request must preserve the diff and session ID: %s", req)
				}
				// Expect the JSON correction only on the second attempt of a JSON retry.
				wantCorrection := i == 1 && tc.wantJSONFix
				// Require the same general correction regardless of the syntax error.
				if strings.Contains(req, "Your previous reply was not valid JSON. Regenerate and return ONLY one valid JSON object matching the required output format.") != wantCorrection {
					t.Errorf("unexpected JSON correction on attempt %d: %s", i+1, req)
				}
				// Ensure the correction does not repeat the malformed reply or nested diagnostic.
				if strings.Contains(req, "Remove the ") || strings.Contains(req, "decode envelope OpenRouter failed") {
					t.Errorf("request echoed malformed output or a nested diagnostic: %s", req)
				}
			}
		})
	}
}

// TestCleanMessage tests that cleanMessage strips wrapper formatting the
// model may add around a commit message — markdown code fences and a single
// matching pair of outer quotes or backticks — while leaving legitimate
// punctuation and multibyte content untouched.
func TestCleanMessage(t *testing.T) {
	// Test cases.
	cases := []struct {
		name string
		in   string // The raw model output.
		want string // The expected cleaned message.
	}{
		{"bare text", "feat(login): add login", "feat(login): add login"},
		{"empty", "", ""},
		{"whitespace only", "  \n\t ", ""},
		{"fenced block", "```\nfeat(login): add login\n```", "feat(login): add login"},
		{"fenced block with language tag", "```commit\nfeat(login): add login\n```", "feat(login): add login"},
		{"fence without newline", "```feat(login): add login```", "feat(login): add login"},
		{"unterminated fence", "```\nfeat(login): add login", "feat(login): add login"},
		{"fence with outer whitespace", "  ```\nfeat(login): add login\n```  ", "feat(login): add login"},
		{"fenced then quoted", "```\n\"feat(login): add login\"\n```", "feat(login): add login"},
		{"double-quoted wrapper", "\"feat(login): add login\"", "feat(login): add login"},
		{"single-quoted wrapper", "'feat(login): add login'", "feat(login): add login"},
		{"backtick wrapper", "`feat(login): add login`", "feat(login): add login"},
		{"wrapper trims inner whitespace", "\" feat(login): add login \"", "feat(login): add login"},
		{"trailing apostrophe preserved", "fix(login): handle trailing '", "fix(login): handle trailing '"},
		{"trailing quote preserved", `docs(login): fix typo in "README"`, `docs(login): fix typo in "README"`},
		{"mismatched wrappers preserved", "\"feat(login): add login'", "\"feat(login): add login'"},
		{"lone quote preserved", "'", "'"},
		{"lone quote pair unwraps", "''", ""},
		{"same-letter ends preserved", "t(login): t", "t(login): t"},
		{"multibyte content untouched", "feat(login): ééé", "feat(login): ééé"},
	}
	// Run the test cases.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Call the function under test.
			got := tscommit.CleanMessage(tc.in)
			// If the cleaned message is not the expected one, fail the test.
			if got != tc.want {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "cleanMessage", Actual: fmt.Sprintf("%q", got), Want: fmt.Sprintf("%q", tc.want)}))
			}
		})
	}
}

// TestNewSessionID verifies the session ID contract: every call yields a
// non-empty identifier and distinct calls yield distinct identifiers.
func TestNewSessionID(t *testing.T) {
	// Generate a small batch of session IDs.
	const n = 100
	seen := make(map[string]bool, n)
	for range n {
		// Generate one session ID.
		id := tscommit.NewSessionID()
		// Check that the identifier is not empty.
		if id == "" {
			t.Error(tserr.Empty("NewSessionID"))
			return
		}
		// Check that the identifier has not been seen before.
		if seen[id] {
			t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "NewSessionID", Actual: fmt.Sprintf("%q", id), Want: "a unique identifier"}))
			return
		}
		// Record the identifier.
		seen[id] = true
	}
}
