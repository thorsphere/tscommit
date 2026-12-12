// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package cli

// Import packages
import (
	"bytes"         // Import the bytes package for reading encoded request bodies.
	"context"       // Import the context package for cancellation-aware HTTP requests.
	"encoding/json" // Import the json package for the generation request and response.
	"fmt"           // Import the fmt package for HTTP status diagnostics.
	"io"            // Import the io package for bounded response reads.
	"net/http"      // Import the http package for outbound service calls.
	"net/url"       // Import the url package for validating the service origin.
	"strings"       // Import the strings package for validating configuration and messages.
	"time"          // Import the time package for the HTTP timeout margin.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for environment and bearer token validation.
	"github.com/thorsphere/tsaiclient"            // Import the tsaiclient package for decoding the structured response.
	"github.com/thorsphere/tscommit"              // Import the tscommit package for the generation time budget.
	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the shared generation contract.
	"github.com/thorsphere/tscommit/internal/git" // Import the git package for the staged diff truncation marker.
	"github.com/thorsphere/tserr"                 // Import the tserr package for structured errors.
	"github.com/thorsphere/tslog"                 // Import the tslog package for cleanup diagnostics.
)

// maxResponseBytes bounds the service response read to 128 KiB.
const maxResponseBytes = 128 << 10

// The environment variable for the service origin.
const serviceUrlEnv = "TSCOMMIT_SERVICE_URL"

// The environment variable for the service bearer token.
const apiTokenEnv = "TSCOMMIT_API_TOKEN"

// serviceClient holds the validated generation URL and bearer credentials.
type serviceClient struct {
	endpoint string // The full HTTPS generation endpoint.
	token    string // The bearer token for the service.
}

// serviceHTTP sends authenticated generation requests with a timeout above the
// service budget. It never follows redirects, so neither token nor diff is resent.
var serviceHTTP = &http.Client{
	Timeout: tscommit.MaxGenerateDuration + 30*time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		// Return the redirect response without issuing a second request.
		return http.ErrUseLastResponse
	},
}

// sendRequest sends req to the service. Tests swap it to avoid network calls.
var sendRequest = serviceHTTP.Do

// newServiceClient returns a client for the configured service, or an error
// if the HTTPS origin or bearer token is missing or invalid.
func newServiceClient() (*serviceClient, error) {
	// Read the configured service origin.
	origin, err := lpsrv.RequireEnv(serviceUrlEnv)
	// Return missing configuration before constructing a request.
	if err != nil {
		return nil, err
	}
	// Parse the origin without retaining parse errors that could expose credentials.
	u, err := url.Parse(strings.TrimSpace(origin))
	// Require a bare HTTPS origin, with at most a trailing slash.
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(origin, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: serviceUrlEnv, Detail: "must be an HTTPS origin without credentials, a path, query, or fragment"})
	}
	// Read the application bearer token.
	token, err := lpsrv.RequireEnv(apiTokenEnv)
	// Fail if the token is missing.
	if err != nil {
		return nil, err
	}
	// Apply the same token grammar as the service.
	if err := lpsrv.ValidateBearerToken(token); err != nil {
		return nil, tserr.Op(&tserr.OpArgs{Op: "validate", Fn: apiTokenEnv, Err: err})
	}
	// Set the generation endpoint on the validated origin.
	u.Path = api.GeneratePath
	// Return the configured client.
	return &serviceClient{endpoint: u.String(), token: token}, nil
}

// fitServiceDiff returns diff unchanged if its JSON payload fits the API limit.
// Otherwise it returns the longest rune-aligned prefix that fits with a marker.
func fitServiceDiff(diff string) (string, error) {
	// Measure the encoded body, including JSON escaping and field overhead.
	body, err := json.Marshal(api.GenerateRequest{Diff: diff})
	// Return the diff unchanged when it fits, or report an encoding failure.
	if err != nil || len(body) <= api.MaxBodyBytes {
		return diff, err
	}
	// Remove any existing marker before shortening the diff.
	text, _ := strings.CutSuffix(diff, git.TruncatedSuffix)
	// Convert to runes so the truncation never splits a UTF-8 character.
	runes := []rune(text)
	// Search all prefix lengths for the first that exceeds the byte budget.
	lo, hi := 0, len(runes)
	// Narrow the search until lo is the longest fitting prefix.
	for lo < hi {
		// Try the upper midpoint to ensure the search advances.
		mid := lo + (hi-lo+1)/2
		// Measure this prefix with the truncation marker included.
		body, err := json.Marshal(api.GenerateRequest{Diff: string(runes[:mid]) + git.TruncatedSuffix})
		// Return an encoding failure to the caller.
		if err != nil {
			return "", err
		}
		// Keep the fitting prefix or try a shorter one.
		if len(body) <= api.MaxBodyBytes {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	// Return the fitting prefix with one truncation marker.
	return string(runes[:lo]) + git.TruncatedSuffix, nil
}

// generate returns the service's message for diff, or an error if the request
// fails or the service does not return a usable message.
func (c *serviceClient) generate(ctx context.Context, diff string) (tsaiclient.JSONResult, error) {
	// Encode the staged diff without changing its whitespace.
	body, err := json.Marshal(api.GenerateRequest{Diff: diff})
	// Return an encoding error before making a network request.
	if err != nil {
		return tsaiclient.JSONResult{}, tserr.Op(&tserr.OpArgs{Op: "encode request", Fn: "commit service", Err: err})
	}
	// Build a cancellation-aware request to the configured endpoint.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	// Report request construction errors.
	if err != nil {
		return tsaiclient.JSONResult{}, tserr.Op(&tserr.OpArgs{Op: "create request", Fn: "commit service", Err: err})
	}
	// Supply the authentication token and JSON media type.
	req.Header.Set("Authorization", "Bearer "+c.token)
	// Identify the request body as JSON.
	req.Header.Set("Content-Type", "application/json")
	// Send the request through the HTTP execution seam.
	res, err := sendRequest(req)
	// Return transport failures without attempting to read a response.
	if err != nil {
		return tsaiclient.JSONResult{}, tserr.Op(&tserr.OpArgs{Op: "send request", Fn: "commit service", Err: err})
	}
	// Release the response body on every outcome.
	defer func() {
		// Report cleanup failures without including response details.
		if err := res.Body.Close(); err != nil {
			tslog.Warn("could not close commit service response body")
		}
	}()
	// Expose only the status code for rejected requests, not arbitrary response content.
	if res.StatusCode != http.StatusOK {
		return tsaiclient.JSONResult{}, tserr.Op(&tserr.OpArgs{Op: "generate message", Fn: "commit service", Err: fmt.Errorf("HTTP %d %s", res.StatusCode, http.StatusText(res.StatusCode))})
	}
	// Look one byte beyond the limit to distinguish a complete body from an oversized one.
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	// Report a response read failure.
	if err != nil {
		return tsaiclient.JSONResult{}, tserr.Op(&tserr.OpArgs{Op: "read response", Fn: "commit service", Err: err})
	}
	// Reject oversized responses before decoding.
	if len(data) > maxResponseBytes {
		return tsaiclient.JSONResult{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "commit service response", Detail: "exceeds size limit"})
	}
	// Decode the full response as a structured completion.
	var result tsaiclient.JSONResult
	// Return a safe error rather than showing unexpected response content.
	if err := json.Unmarshal(data, &result); err != nil {
		return tsaiclient.JSONResult{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "commit service response", Detail: "expected a JSON message"})
	}
	// Reject truncated responses and ambiguous results before offering a commit.
	if result.Truncated || len(result.Envelope.Findings) > 1 {
		return tsaiclient.JSONResult{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "commit service response", Detail: "expected one complete finding"})
	}
	// Do not offer to commit an empty or missing message.
	if len(result.Envelope.Findings) == 0 || strings.TrimSpace(result.Envelope.Findings[0]) == "" {
		return tsaiclient.JSONResult{}, tserr.Empty("commit service message")
	}
	// Return the validated response with all completion metadata intact.
	return result, nil
}
