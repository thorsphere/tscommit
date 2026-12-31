// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package cli_test

// Import packages
import (
	"context"       // Import the context package for request context assertions.
	"encoding/json" // Import the json package for measuring encoded request sizes.
	"errors"        // Import the errors package for scripted transport failures.
	"io"            // Import the io package for in-memory HTTP response bodies.
	"net/http"      // Import the http package for exercising the HTTP seam.
	"slices"        // Import the slices package for comparing findings.
	"strings"       // Import the strings package for constructing diffs and responses.
	"testing"       // Import the testing package for table-driven tests.
	"time"          // Import the time package for completion duration fixtures.
	"unicode/utf8"  // Import the utf8 package for truncation boundary checks.

	"github.com/thorsphere/tsaiclient"            // Import the tsaiclient package for the response type.
	"github.com/thorsphere/tscommit/internal/api" // Import the api package for request size checks.
	"github.com/thorsphere/tscommit/internal/cli" // Import the cli package under test.
	"github.com/thorsphere/tscommit/internal/git" // Import the git package for the truncation marker.
	"github.com/thorsphere/tserr"                 // Import the tserr package for test assertions.
)

// TestNewServiceClient verifies fail-fast service configuration validation.
func TestNewServiceClient(t *testing.T) {
	// Define valid and invalid service configurations.
	cases := []struct {
		name    string // The test case name.
		origin  string // The configured service URL.
		token   string // The configured bearer token.
		wantErr string // The expected diagnostic substring, if any.
	}{
		{"valid origin", "https://service.example", "test-token", ""},
		{"origin with trailing slash", "https://service.example/", "test-token", ""},
		{"uppercase scheme origin", "HTTPS://service.example", "test-token", ""},
		{"loopback localhost origin", "http://localhost:8081", "test-token", ""},
		{"loopback IPv4 origin", "http://127.0.0.1:8081", "test-token", ""},
		{"loopback IPv6 origin", "http://[::1]:8081", "test-token", ""},
		{"missing origin", "", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"malformed origin", "https://%", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"insecure origin", "http://service.example", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"missing host", "https:///", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"bare port colon", "https://service.example:", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"zero port", "https://service.example:0", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"out-of-range port", "https://service.example:65536", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"credentials in URL", "https://private-value@service.example", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"path in URL", "https://service.example/commit/generate", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"query in URL", "https://service.example?secret=private-value", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"fragment in URL", "https://service.example#private-value", "test-token", "TSCOMMIT_SERVICE_URL"},
		{"missing token", "https://service.example", "", "TSCOMMIT_API_TOKEN"},
		{"invalid token", "https://service.example", "private-value with spaces", "TSCOMMIT_API_TOKEN"},
	}
	// Exercise each configuration without opening a connection.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Install the URL under test.
			t.Setenv("TSCOMMIT_SERVICE_URL", tc.origin)
			// Install the bearer token under test.
			t.Setenv("TSCOMMIT_API_TOKEN", tc.token)
			// Construct the service client.
			client, err := cli.NewServiceClient()
			// Expect a configured client only on success.
			if tc.wantErr == "" {
				// Report unexpected errors or missing clients.
				if err != nil {
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewServiceClient", Err: err}))
				}
				// Assert that the constructor returned a client.
				if client == nil {
					t.Fatal(tserr.Empty("service client"))
				}
				// No further checks are needed on success.
				return
			}
			// Expect a diagnostic without leaking credentials.
			if err == nil {
				t.Fatal(tserr.NilFailed("NewServiceClient"))
			}
			// Check the error names the offending setting and omits private input.
			if !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "private-value") {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "configuration diagnostic", Actual: err.Error(), Want: tc.wantErr}))
			}
		})
	}
}

// TestFitServiceDiff verifies the encoded byte limit and rune-aligned prefix.
func TestFitServiceDiff(t *testing.T) {
	// Reserve the JSON wrapper and escaped truncation marker in boundary cases.
	budget := api.MaxBodyBytes - len(`{"diff":"\n... (truncated)"}`)
	// Exercise exact fits, multi-byte input, and escape expansion.
	cases := []struct {
		name string // The test case name.
		diff string // The staged diff, possibly already truncated by git.
		want string // The full diff or expected marked prefix.
	}{
		{"preserves whitespace", " +line\n", " +line\n"},
		{"exact encoded limit", strings.Repeat("x", api.MaxBodyBytes-len(`{"diff":""}`)), strings.Repeat("x", api.MaxBodyBytes-len(`{"diff":""}`))},
		{"multibyte diff", strings.Repeat("😀", 40000), strings.Repeat("😀", budget/4) + git.TruncatedSuffix},
		{"JSON escapes and existing marker", strings.Repeat("<", 30000) + git.TruncatedSuffix, strings.Repeat("<", budget/6) + git.TruncatedSuffix},
	}
	// Check that each outgoing diff fits the actual wire encoding.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Fit the input to the service request limit.
			got, err := cli.FitServiceDiff(tc.diff)
			// A string-only payload must be encodable.
			if err != nil {
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "FitServiceDiff", Err: err}))
			}
			// Compare the actual and expected diffs without dumping large payloads.
			if got != tc.want || !utf8.ValidString(got) {
				t.Errorf("incorrect or invalid UTF-8 diff: got %d bytes, want %d", len(got), len(tc.want))
			}
			// Measure the actual request encoding.
			body, err := json.Marshal(api.GenerateRequest{Diff: got})
			// Fail when encoding returns an error.
			if err != nil {
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "Marshal", Err: err}))
			}
			// Ensure the encoded request is accepted by the body limit.
			if len(body) > api.MaxBodyBytes {
				t.Errorf("encoded request size = %d, limit = %d", len(body), api.MaxBodyBytes)
			}
		})
	}
}

// TestServiceGenerate verifies the wire request, response metadata, and errors.
func TestServiceGenerate(t *testing.T) {
	// Configure the test client without a local provider credential.
	t.Setenv("TSCOMMIT_SERVICE_URL", "https://service.example/")
	// Set the test service token.
	t.Setenv("TSCOMMIT_API_TOKEN", "test-token")
	// Construct the client used by all cases.
	client, err := cli.NewServiceClient()
	// Require valid configuration before testing transport behavior.
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewServiceClient", Err: err}))
	}
	// Define a request diff with significant whitespace.
	const diff = "diff --git a/file b/file\n+  indentation\n"
	// Define the response metadata common to both success cases.
	baseResult := tsaiclient.JSONResult{
		Envelope: tsaiclient.Envelope{Findings: []string{"feat(cli): use service"}, Confidence: 0.91},
		Model:    "remote-model",
		Usage:    tsaiclient.Usage{PromptTokens: 32, CompletionTokens: 10, ReasoningTokens: 5, TotalTokens: 42, Cost: 0.002},
		Elapsed:  2400 * time.Millisecond,
	}
	// Define service responses and failure cases.
	cases := []struct {
		name       string // The test case name.
		status     int    // The response status, or zero for a transport failure.
		body       string // The response body.
		wantErr    string // The expected diagnostic substring, if any.
		wantEffort string // The configured reasoning effort expected on success.
	}{
		{"success", http.StatusOK, `{"Envelope":{"findings":["feat(cli): use service"],"confidence":0.91},"Model":"remote-model","ReasoningEffort":"medium","Truncated":false,"Usage":{"PromptTokens":32,"CompletionTokens":10,"ReasoningTokens":5,"TotalTokens":42,"Cost":0.002},"Elapsed":2400000000}`, "", "medium"},
		{"success without effort field", http.StatusOK, `{"Envelope":{"findings":["feat(cli): use service"],"confidence":0.91},"Model":"remote-model","Truncated":false,"Usage":{"PromptTokens":32,"CompletionTokens":10,"ReasoningTokens":5,"TotalTokens":42,"Cost":0.002},"Elapsed":2400000000}`, "", ""},
		{"unauthorized", http.StatusUnauthorized, "private-response", "HTTP 401", ""},
		{"redirect", http.StatusTemporaryRedirect, "private-response", "HTTP 307", ""},
		{"server error", http.StatusInternalServerError, "private-response", "HTTP 500", ""},
		{"transport failure", 0, "", "transport failure", ""},
		{"malformed JSON", http.StatusOK, "private-response", "expected a JSON message", ""},
		{"empty message", http.StatusOK, `{"Envelope":{"findings":["  "]}}`, "commit service message", ""},
		{"missing finding", http.StatusOK, `{"Envelope":{"findings":[]}}`, "commit service message", ""},
		{"multiple findings", http.StatusOK, `{"Envelope":{"findings":["first","second"]}}`, "expected one complete finding", ""},
		{"truncated finding", http.StatusOK, `{"Envelope":{"findings":["partial"]},"Truncated":true}`, "expected one complete finding", ""},
		{"oversized response", http.StatusOK, strings.Repeat("x", (128<<10)+1), "exceeds size limit", ""},
	}
	// Run through the real encoder and decoder without network access.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Create the context to be propagated to the request.
			ctx, cancel := context.WithCancel(context.Background())
			// Release the context at the end of the subtest.
			defer cancel()
			// Inspect the outgoing request and supply a scripted response.
			t.Cleanup(cli.SetSendRequest(func(req *http.Request) (*http.Response, error) {
				// Check the request target, method, and context.
				if req.Method != http.MethodPost || req.URL.String() != "https://service.example/commit/generate" || req.Context() != ctx {
					t.Errorf("unexpected request method, URL, or context: %s %s", req.Method, req.URL)
				}
				// Check authentication and content type without logging the token.
				if req.Header.Get("Authorization") != "Bearer test-token" || req.Header.Get("Content-Type") != "application/json" {
					t.Error("unexpected authentication or content type header")
				}
				// Decode the same JSON shape the deployed service expects.
				var payload api.GenerateRequest
				// Verify the body round-trips the original diff.
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Error(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "Decode request", Err: err}))
				} else if payload.Diff != diff {
					t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "diff", Actual: payload.Diff, Want: diff}))
				}
				// Return the scripted transport error when applicable.
				if tc.status == 0 {
					return nil, errors.New("transport failure")
				}
				// Return the scripted HTTP response.
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}))
			// Generate a message over the faked transport.
			got, err := cli.Generate(client, ctx, diff)
			// Check the metadata on success.
			if tc.wantErr == "" {
				// Report unexpected generation failures.
				if err != nil {
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "Generate", Err: err}))
				}
				// Copy the common result for the current success case.
				want := baseResult
				// Set the effort expected for the current response.
				want.ReasoningEffort = tc.wantEffort
				// Check all completion metadata and the envelope.
				if got.Model != want.Model || got.ReasoningEffort != want.ReasoningEffort || got.Truncated != want.Truncated || got.Usage != want.Usage || got.Elapsed != want.Elapsed ||
					got.Envelope.Confidence != want.Envelope.Confidence || !slices.Equal(got.Envelope.Findings, want.Envelope.Findings) {
					t.Errorf("message = %+v, want %+v", got, want)
				}
				// No further checks are needed on success.
				return
			}
			// Require a diagnostic on failure.
			if err == nil {
				t.Fatal(tserr.NilFailed("Generate"))
			}
			// Report useful status or error context without exposing the response body.
			if !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "private-response") {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "service diagnostic", Actual: err.Error(), Want: tc.wantErr}))
			}
		})
	}
}
