// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web_test

// Import packages
import (
	"errors"            // Import the errors package to simulate response write failures.
	"net/http"          // Import the net/http package for method and status constants.
	"net/http/httptest" // Import the net/http/httptest package for in-process HTTP requests.
	"strconv"           // Import the strconv package for formatting sizes and Content-Length checks.
	"strings"           // Import the strings package for checking asset content and headers.
	"testing"           // Import the testing package for table-driven route tests.

	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the shared frontend contract.
	"github.com/thorsphere/tscommit/internal/web" // Import the web package under test.
	"github.com/thorsphere/tserr"                 // Import the tserr package for test diagnostics.
)

// expectedCSP is the exact Content-Security-Policy expected on all frontend asset responses.
const expectedCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// failingResponseWriter is an http.ResponseWriter whose Write always fails,
// used to verify error-logging behavior in webAsset without panicking.
type failingResponseWriter struct {
	header http.Header // The response header map recorded before writing.
	status int         // The HTTP status code passed to WriteHeader, if any.
	writes int         // The number of Write calls attempted by the handler.
	err    error       // The error returned from Write.
}

// Header returns the header map for the fake response writer.
func (f *failingResponseWriter) Header() http.Header {
	// Return the recorded header map.
	return f.header
}

// WriteHeader records status on the fake response writer.
func (f *failingResponseWriter) WriteHeader(status int) {
	// Store the status code.
	f.status = status
}

// Write counts the call and returns the configured error.
func (f *failingResponseWriter) Write(_ []byte) (int, error) {
	// Record the write attempt.
	f.writes++
	// Return zero bytes written and the simulated failure.
	return 0, f.err
}

// checkString reports a mismatch between got and want for field.
func checkString(t *testing.T, field, got, want string) {
	// Attribute failures to the calling test.
	t.Helper()
	// Check for a mismatch before reporting an error.
	if got != want {
		// Report the actual and expected strings.
		t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: field, Actual: got, Want: want}))
	}
}

// TestWebRoutes verifies that the frontend serves the page and assets, exposes
// local health, and uses a browser-facing endpoint instead of the upstream URL.
func TestWebRoutes(t *testing.T) {
	// Construct the frontend without an application token or provider key.
	handler, err := web.NewHandler("https://upstream.example")
	// Stop if the server could not be constructed.
	if err != nil {
		// Report the unexpected construction error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewHandler", Err: err}))
	}
	// Define frontend routes alongside boundaries that must remain unchanged.
	cases := []struct {
		name        string   // The scenario name.
		method      string   // The HTTP request method.
		path        string   // The HTTP request path.
		status      int      // The expected response status.
		contentType string   // The expected MIME type for a frontend response.
		contains    []string // The expected response body fragments.
	}{
		{"page", http.MethodGet, "/", http.StatusOK, "text/html; charset=utf-8", []string{
			`data-endpoint="` + api.GeneratePath + `"`, `data-max-bytes="` + strconv.Itoa(api.MaxBodyBytes) + `"`,
			`href="/assets/app.css"`, `src="/assets/app.js"`, `type="password"`,
			`<dl id="generation-details" aria-label="Generation statistics" hidden></dl>`,
			`id="confidence" class="confidence" hidden`, `id="confidence-score"`,
			`<meter id="confidence-meter" min="0" max="1"`, `aria-describedby="confidence-detail"`,
		}},
		{"page HEAD", http.MethodHead, "/", http.StatusOK, "text/html; charset=utf-8", nil},
		{"stylesheet", http.MethodGet, "/assets/app.css", http.StatusOK, "text/css; charset=utf-8", []string{
			"color-scheme:", `data-tier="very-low"`, `data-tier="low"`, `data-tier="moderate"`, `data-tier="high"`,
			"#generation-details:not([hidden])", "flex-wrap: wrap", "font-variant-numeric: tabular-nums", "text-overflow: ellipsis",
		}},
		{"stylesheet HEAD", http.MethodHead, "/assets/app.css", http.StatusOK, "text/css; charset=utf-8", nil},
		{"script", http.MethodGet, "/assets/app.js", http.StatusOK, "text/javascript; charset=utf-8", []string{
			"form.dataset.endpoint", "envelope?.findings", "showConfidence(envelope.confidence)",
			"renderGenerationStats(diff, result)", "generationDetails.replaceChildren(...items)", "modelName.title = model",
		}},
		{"script HEAD", http.MethodHead, "/assets/app.js", http.StatusOK, "text/javascript; charset=utf-8", nil},
		{"old stylesheet route absent", http.MethodGet, "/assets/commit.css", http.StatusNotFound, "", nil},
		{"old script route absent", http.MethodGet, "/assets/commit.js", http.StatusNotFound, "", nil},
		{"unhandled page", http.MethodGet, "/missing", http.StatusNotFound, "", nil},
		{"unhandled asset", http.MethodGet, "/assets/missing.js", http.StatusNotFound, "", nil},
		{"page POST", http.MethodPost, "/", http.StatusMethodNotAllowed, "", nil},
		{"frontend health", http.MethodGet, "/web/healthz", http.StatusOK, "", []string{"ok\n"}},
		{"legacy frontend health route absent", http.MethodGet, "/healthz", http.StatusNotFound, "", nil},
		{"proxy requires a bearer token", http.MethodPost, api.GeneratePath, http.StatusUnauthorized, "", nil},
		{"proxy is POST only", http.MethodGet, api.GeneratePath, http.StatusMethodNotAllowed, "", nil},
		{"old proxy route absent", http.MethodPost, "/api/commit-message", http.StatusNotFound, "", nil},
	}
	// Verify each route without opening a listener.
	for _, tc := range cases {
		// Run one request scenario.
		t.Run(tc.name, func(t *testing.T) {
			// Capture the response in memory.
			w := httptest.NewRecorder()
			// Dispatch the request through the real service mux.
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			// Verify the response status.
			if w.Code != tc.status {
				// Report the unexpected status.
				t.Errorf("status = %d, want %d", w.Code, tc.status)
			}
			// Read the response contents once for all checks.
			body := w.Body.String()
			// Verify frontend-specific headers when an asset was requested.
			if tc.contentType != "" {
				// Check the MIME type expected by the browser.
				checkString(t, "Content-Type", w.Header().Get("Content-Type"), tc.contentType)
				// Verify that the browser cannot reinterpret the type.
				checkString(t, "X-Content-Type-Options", w.Header().Get("X-Content-Type-Options"), "nosniff")
				// Verify that browser assets are not cached across deploys.
				checkString(t, "Cache-Control", w.Header().Get("Cache-Control"), "no-store")
				// Verify that outbound requests omit the Referer header.
				checkString(t, "Referrer-Policy", w.Header().Get("Referrer-Policy"), "no-referrer")
				// Verify the exact same-origin content security policy.
				checkString(t, "Content-Security-Policy", w.Header().Get("Content-Security-Policy"), expectedCSP)
				// Check Content-Length against the actual body for GET and non-zero for HEAD.
				gotLen, err := strconv.Atoi(w.Header().Get("Content-Length"))
				// Require a valid positive numeric Content-Length header.
				if err != nil || gotLen <= 0 {
					// Report the missing or invalid Content-Length.
					t.Errorf("Content-Length = %q, want positive integer", w.Header().Get("Content-Length"))
				}
				// Require GET Content-Length to match the written body byte count.
				if tc.method == http.MethodGet && gotLen != len(body) {
					// Report the length mismatch.
					t.Errorf("Content-Length = %d, want %d", gotLen, len(body))
				}
			}
			// Require HEAD responses to omit the body.
			if tc.method == http.MethodHead {
				// Compare the body to an empty string.
				checkString(t, "HEAD body", body, "")
			}
			// Check that browser assets never direct the browser to the upstream host.
			if strings.Contains(body, "upstream.example") {
				// Report the leaked upstream origin.
				t.Error("response exposes the upstream origin")
			}
			// Verify expected content fragments without depending on formatting.
			for _, want := range tc.contains {
				// Check whether the response includes the expected fragment.
				if !strings.Contains(body, want) {
					// Report the missing fragment.
					t.Errorf("response does not contain %q", want)
				}
			}
		})
	}
}

// TestRegisterWebRoutesErrors verifies that startup fails cleanly when the
// embedded HTML template cannot be parsed or executed. It swaps webHTML and
// must not call t.Parallel.
func TestRegisterWebRoutesErrors(t *testing.T) {
	// Cover both template parse failure and template execution failure.
	cases := []struct {
		name string // The scenario name.
		html string // The invalid template content.
	}{
		{"invalid template syntax", "{{.Unclosed"},
		{"missing template field", "{{.MissingField}}"},
	}
	// Run each error scenario serially because webHTML is package-global.
	for _, tc := range cases {
		// Run one template failure scenario.
		t.Run(tc.name, func(t *testing.T) {
			// Replace the embedded template for this subtest.
			t.Cleanup(web.SetWebHTML(tc.html))
			// Attempt to build the frontend handler.
			handler, err := web.NewHandler("https://upstream.example")
			// Require a startup error rather than serving a broken page.
			if err == nil {
				// Report the missing error.
				t.Fatal(tserr.NilFailed("NewHandler"))
			}
			// Require a nil handler when route registration fails.
			if handler != nil {
				// Report the unexpected partial handler.
				t.Error("expected nil handler when template fails")
			}
		})
	}
}

// TestWebAssetWriteError verifies that a response write failure is handled
// without panicking after setting the expected headers.
func TestWebAssetWriteError(t *testing.T) {
	// Construct an asset handler with deterministic content.
	h := web.WebAsset("text/plain; charset=utf-8", "hello")
	// Use a fake ResponseWriter that fails on Write.
	w := &failingResponseWriter{
		header: make(http.Header),
		err:    errors.New("broken pipe"),
	}
	// Serve a GET request into the failing writer.
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	// Confirm the handler attempted to write the asset body.
	if w.writes != 1 {
		// Report the unexpected number of writes.
		t.Errorf("writes = %d, want 1", w.writes)
	}
	// Confirm security headers were still applied before the write failed.
	checkString(t, "Content-Type", w.Header().Get("Content-Type"), "text/plain; charset=utf-8")
	// Confirm Content-Length matches the asset length.
	checkString(t, "Content-Length", w.Header().Get("Content-Length"), "5")
}
