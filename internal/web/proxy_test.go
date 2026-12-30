// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web_test

// Import packages
import (
	"context"           // Import the context package for testing cancellation propagation.
	"errors"            // Import the errors package to simulate network and I/O failures.
	"fmt"               // Import the fmt package to wrap deadline errors.
	"io"                // Import the io package for request reads and fake response bodies.
	"net/http"          // Import the net/http package for request and response types.
	"net/http/httptest" // Import the net/http/httptest package for in-process requests.
	"strings"           // Import the strings package for body fixtures and leak checks.
	"testing"           // Import the testing package for table-driven tests.

	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the upstream route and size limit.
	"github.com/thorsphere/tscommit/internal/web" // Import the web package and its HTTP seam.
	"github.com/thorsphere/tserr"                 // Import the tserr package for error assertions.
	"github.com/thorsphere/tsweb"                 // Import the tsweb package for default security header constants.
)

// errReadCloser is an io.ReadCloser that returns scripted read and close errors
// for exercising request/response I/O failure paths.
type errReadCloser struct {
	r        io.Reader // The underlying reader used when readErr is nil.
	readErr  error     // The error returned by Read when non-nil.
	closeErr error     // The error returned by Close when non-nil.
}

// Read delegates to r or returns readErr if configured.
func (e *errReadCloser) Read(p []byte) (int, error) {
	// Return the scripted read error when present.
	if e.readErr != nil {
		// Report zero bytes read and the configured error.
		return 0, e.readErr
	}
	// Delegate to the underlying reader.
	return e.r.Read(p)
}

// Close returns closeErr.
func (e *errReadCloser) Close() error {
	// Return the scripted close error (or nil).
	return e.closeErr
}

// TestProxyGeneration verifies the HTTP boundary between the frontend and API.
func TestProxyGeneration(t *testing.T) {
	// Create a frontend with a fixed upstream host, server-side token, and OIDC auth.
	handler, err := web.NewHandler("https://upstream.example/", testAPIToken, newTestAuthenticator(t))
	// Refuse to proceed if construction failed.
	if err != nil {
		// Report the unexpected failure.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewHandler", Err: err}))
	}
	// Mint a valid signed session cookie for authenticated proxy requests.
	sessionCookie := newTestSessionCookie(t, "user-123")
	// Define the default input and the expected complete API response.
	const (
		body  = `{"diff":" diff --git a/x b/x\n"}`                                       // The encoded input, with significant diff whitespace.
		valid = `{"Envelope":{"findings":["feat(web): add frontend"],"confidence":0.9}}` // A successful response without model metadata.
	)
	// Cover session enforcement, CSRF protection, input validation, forwarding, and upstream failures.
	cases := []struct {
		name       string   // The scenario name.
		noSession  bool     // Whether to omit the signed session cookie.
		fetchSite  string   // Custom Sec-Fetch-Site header value; "-" omits it.
		origin     string   // Custom Origin header value; "-" omits it.
		media      string   // A custom request content type, or empty for JSON.
		body       string   // A custom request body, or empty for the default body.
		reqReadErr error    // A simulated error reading the incoming request body.
		upStatus   int      // The upstream status, or zero when no response is needed.
		upBody     string   // The response body from the API.
		upReadErr  error    // A simulated error reading the upstream response body.
		upCloseErr error    // A simulated error closing the upstream response body.
		upErr      error    // The transport error to simulate when non-nil.
		wantStatus int      // The expected frontend status.
		wantModel  string   // The expected model identifier in a successful response.
		wantFields []string // The additional JSON metadata expected in the browser response.
	}{
		{name: "success with generation metadata", upStatus: 200, upBody: `{"Envelope":{"findings":["feat(web): add frontend"],"confidence":0.9},"Model":"provider/model","ReasoningEffort":"low","Usage":{"TotalTokens":412,"Cost":0.00031},"Elapsed":2400000000}`, wantStatus: 200, wantModel: "provider/model", wantFields: []string{`"ReasoningEffort":"low"`, `"TotalTokens":412`, `"Cost":0.00031`, `"Elapsed":2400000000`}},
		{name: "success with Origin only", fetchSite: "-", origin: "https://web.example.test", upStatus: 200, upBody: valid, wantStatus: 200},
		{name: "success with Sec-Fetch-Site only", fetchSite: "same-origin", origin: "-", upStatus: 200, upBody: valid, wantStatus: 200},
		{name: "success with same-origin Sec-Fetch-Site and null Origin", fetchSite: "same-origin", origin: "null", upStatus: 200, upBody: valid, wantStatus: 200},
		{name: "null Origin without Sec-Fetch-Site rejected", fetchSite: "-", origin: "null", wantStatus: 403},
		{name: "success without model", upStatus: 200, upBody: valid, wantStatus: 200},
		{name: "exact limit", body: strings.Repeat(" ", api.MaxBodyBytes-len(body)) + body, upStatus: 200, upBody: valid, wantStatus: 200},
		{name: "missing session cookie", noSession: true, wantStatus: 401},
		{name: "missing CSRF headers", fetchSite: "-", origin: "-", wantStatus: 403},
		{name: "cross-site Fetch Metadata", fetchSite: "cross-site", origin: "https://web.example.test", wantStatus: 403},
		{name: "same-site Fetch Metadata rejected", fetchSite: "same-site", origin: "https://web.example.test", wantStatus: 403},
		{name: "mismatched Origin", fetchSite: "same-origin", origin: "https://evil.example.test", wantStatus: 403},
		{name: "malformed Origin", fetchSite: "same-origin", origin: "https://web.example.test/extra", wantStatus: 403},
		{name: "unsupported media type", media: "text/plain", wantStatus: 415},
		{name: "malformed media type", media: "application/json; ;", wantStatus: 415},
		{name: "over limit", body: strings.Repeat(" ", api.MaxBodyBytes-len(body)+1) + body, wantStatus: 413},
		{name: "request body read error", reqReadErr: errors.New("connection reset"), wantStatus: 400},
		{name: "API validates JSON", body: `{`, upStatus: 400, upBody: "private API error", wantStatus: 400},
		{name: "upstream authentication failure maps to 502", upStatus: 401, upBody: "private API error", wantStatus: 502},
		{name: "upstream payload too large", upStatus: 413, upBody: "private API error", wantStatus: 413},
		{name: "upstream rate limited", upStatus: 429, upBody: "private API error", wantStatus: 429},
		{name: "upstream internal error", upStatus: 500, upBody: "private API error", wantStatus: 500},
		{name: "upstream gateway timeout", upStatus: 504, upBody: "private API error", wantStatus: 504},
		{name: "redirect rejected", upStatus: 307, upBody: "private API error", wantStatus: 502},
		{name: "network failure", upErr: errors.New("private API error"), wantStatus: 502},
		{name: "timeout", upErr: context.DeadlineExceeded, wantStatus: 504},
		{name: "wrapped timeout", upErr: fmt.Errorf("upstream call: %w", context.DeadlineExceeded), wantStatus: 504},
		{name: "upstream body read error", upStatus: 200, upReadErr: errors.New("private API error"), wantStatus: 502},
		{name: "upstream body read timeout", upStatus: 200, upReadErr: context.DeadlineExceeded, wantStatus: 504},
		{name: "upstream body close error", upStatus: 200, upBody: valid, upCloseErr: errors.New("close failed"), wantStatus: 200},
		{name: "oversized response", upStatus: 200, upBody: strings.Repeat(" ", (128<<10)+1), wantStatus: 502},
		{name: "malformed response", upStatus: 200, upBody: "private API error", wantStatus: 502},
		{name: "missing message", upStatus: 200, upBody: `{}`, wantStatus: 502},
		{name: "blank message", upStatus: 200, upBody: `{"Envelope":{"findings":["   "]}}`, wantStatus: 502},
		{name: "multiple messages", upStatus: 200, upBody: `{"Envelope":{"findings":["feat(a): one","feat(b): two"]}}`, wantStatus: 502},
		{name: "truncated result", upStatus: 200, upBody: `{"Truncated":true,"Envelope":{"findings":["incomplete"]}}`, wantStatus: 502},
	}
	// Execute cases serially because they share the request seam.
	for _, tc := range cases {
		// Run the request and inspect both sides of the boundary.
		t.Run(tc.name, func(t *testing.T) {
			// Default to a valid input body unless a case specifies another.
			input := body
			// Apply the case override if one was supplied.
			if tc.body != "" {
				// Keep the test input unchanged for outbound comparison.
				input = tc.body
			}
			// Build a same-origin request with a query that must not be forwarded.
			r := httptest.NewRequest(http.MethodPost, "https://web.example.test"+api.GeneratePath+"?target=https://other.example", strings.NewReader(input))
			// Replace the request body when simulating an incoming read error.
			if tc.reqReadErr != nil {
				// Inject the failing reader on the request.
				r.Body = &errReadCloser{readErr: tc.reqReadErr}
			}
			// Use a media type parameter to exercise proper MIME parsing.
			r.Header.Set("Content-Type", "application/json; charset=utf-8")
			// Override the content type for media rejection cases.
			if tc.media != "" {
				// Set the custom content type.
				r.Header.Set("Content-Type", tc.media)
			}
			// Include sensitive headers that must not be forwarded to the API.
			if !tc.noSession {
				r.AddCookie(sessionCookie)
			}
			r.Header.Set("Authorization", "Bearer browser-supplied-token-ignored")
			// Apply default same-origin CSRF headers unless overridden.
			switch tc.fetchSite {
			case "":
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			case "-":
				// Leave Sec-Fetch-Site omitted.
			default:
				r.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			switch tc.origin {
			case "":
				r.Header.Set("Origin", "https://web.example.test")
			case "-":
				// Leave Origin omitted.
			default:
				r.Header.Set("Origin", tc.origin)
			}
			// Count outbound calls to verify local rejection.
			calls := 0
			// Replace network execution with a scripted result.
			t.Cleanup(web.SetSendRequest(func(out *http.Request) (*http.Response, error) {
				// Record the forwarding attempt.
				calls++
				// Verify the fixed destination and outbound header allowlist.
				checkString(t, "URL", out.URL.String(), "https://upstream.example"+api.GeneratePath)
				// Confirm the method is unchanged.
				checkString(t, "method", out.Method, http.MethodPost)
				// Confirm the server-side API_TOKEN is injected instead of any browser Authorization header.
				checkString(t, "Authorization", out.Header.Get("Authorization"), "Bearer "+testAPIToken)
				// Confirm unrelated browser headers were dropped.
				checkString(t, "Cookie", out.Header.Get("Cookie"), "")
				// Confirm the upstream receives JSON media type.
				checkString(t, "Content-Type", out.Header.Get("Content-Type"), "application/json")
				// Confirm the upstream receives JSON accept header.
				checkString(t, "Accept", out.Header.Get("Accept"), "application/json")
				// Verify that disconnects cancel upstream work.
				if out.Context() != r.Context() {
					// Report a disconnected request context.
					t.Error("proxy did not preserve the incoming context")
				}
				// Read the forwarded body to verify byte-for-byte preservation.
				got, err := io.ReadAll(out.Body)
				// Require a readable request body.
				if err != nil {
					// Report an unexpected read failure.
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "read outbound request", Err: err}))
				}
				// Confirm whitespace and JSON escaping are unchanged.
				checkString(t, "body", string(got), input)
				// Simulate a transport failure when specified.
				if tc.upErr != nil {
					// Return the scripted failure.
					return nil, tc.upErr
				}
				// Wrap the response body to support scripted read and close errors.
				resBody := &errReadCloser{
					r:        strings.NewReader(tc.upBody),
					readErr:  tc.upReadErr,
					closeErr: tc.upCloseErr,
				}
				// Return the scripted upstream response with headers that must remain private.
				return &http.Response{StatusCode: tc.upStatus, Body: resBody, Header: http.Header{"Location": {"https://other.example"}, "Set-Cookie": {"upstream=private"}}}, nil
			}))
			// Dispatch the browser request through the frontend's router.
			w := httptest.NewRecorder()
			// Capture the response without a network listener.
			handler.ServeHTTP(w, r)
			// Verify the status returned to the browser.
			if w.Code != tc.wantStatus {
				// Report the status mismatch.
				t.Errorf("status = %d, want %d", w.Code, tc.wantStatus)
			}
			// Verify that valid requests make one call and rejected requests make none.
			if (tc.upStatus == 0 && tc.upErr == nil && calls != 0) || ((tc.upStatus != 0 || tc.upErr != nil) && calls != 1) {
				// Report an unexpected number of forwarded requests.
				t.Errorf("upstream calls = %d", calls)
			}
			// Check proxy security headers only on requests that reach proxyGeneration.
			if !tc.noSession {
				checkString(t, "Cache-Control", w.Header().Get("Cache-Control"), "no-store")
				checkString(t, "X-Content-Type-Options", w.Header().Get("X-Content-Type-Options"), "nosniff")
				checkString(t, "X-Frame-Options", w.Header().Get("X-Frame-Options"), "DENY")
				checkString(t, "Referrer-Policy", w.Header().Get("Referrer-Policy"), "no-referrer")
				checkString(t, "Cross-Origin-Resource-Policy", w.Header().Get("Cross-Origin-Resource-Policy"), "same-origin")
				checkString(t, "Strict-Transport-Security", w.Header().Get("Strict-Transport-Security"), tsweb.DefaultHSTS)
			}
			// Confirm redirects are not passed back to the browser.
			checkString(t, "Location", w.Header().Get("Location"), "")
			// Confirm cookies cannot be installed by the upstream.
			checkString(t, "Set-Cookie", w.Header().Get("Set-Cookie"), "")
			// Verify that successful responses preserve the message and report the expected model.
			if tc.wantStatus == http.StatusOK {
				// Check that the response still contains the generated message.
				if !strings.Contains(w.Body.String(), `"findings":["feat(web): add frontend"]`) {
					// Report the missing message.
					t.Error(tserr.Empty("commit message"))
				}
				// Check the exact JSON key and model identifier read by the browser.
				if !strings.Contains(w.Body.String(), fmt.Sprintf(`"Model":%q`, tc.wantModel)) {
					// Report the unexpected model metadata.
					t.Errorf("response %s does not contain model %q", w.Body.String(), tc.wantModel)
				}
				// Check that browser summary fields survive proxy decoding and encoding.
				for _, field := range tc.wantFields {
					// Report any metadata lost in forwarding.
					if !strings.Contains(w.Body.String(), field) {
						t.Errorf("response %s does not contain %s", w.Body.String(), field)
					}
				}
			}
			// Reject leaks in client-visible error bodies.
			if strings.Contains(w.Body.String(), "private API error") {
				// Report that upstream diagnostics were not sanitized.
				t.Error("response contains private upstream diagnostics")
			}
		})
	}
}
