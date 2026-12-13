// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web_test

// Import packages
import (
	"context"           // Import the context package for lifecycle tests.
	"errors"            // Import the errors package for a simulated listener failure.
	"net/http"          // Import the net/http package for handler types and statuses.
	"net/http/httptest" // Import the net/http/httptest package for checking the startup handler.
	"strings"           // Import the strings package for verifying error sanitization.
	"testing"           // Import the testing package for table-driven cases.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for the runtime options type.
	"github.com/thorsphere/tscommit/internal/web" // Import the web package and lifecycle seam.
	"github.com/thorsphere/tserr"                 // Import the tserr package for assertions.
)

// TestNewHandler validates which API URLs may receive the user credential and diff.
func TestNewHandler(t *testing.T) {
	// Cover supported origins, case normalization, port bounds, and disallowed URL components.
	cases := []struct {
		origin string // The configured API origin.
		valid  bool   // Whether startup should accept the origin.
	}{
		{"https://upstream.example/", true},
		{"https://upstream.example:443", true},
		{"HTTPS://upstream.example", true},
		{"http://127.0.0.1:8081", true},
		{"http://localhost:8081", true},
		{"HTTP://LOCALHOST:8081", true},
		{"http://[::1]:8081", true},
		{"", false},
		{"http://upstream.example", false},
		{"http://localhost.example", false},
		{"ftp://upstream.example", false},
		{"https:upstream.example", false},
		{"https://user:secret-pass@upstream.example", false},
		{"https://upstream.example/api", false},
		{"https://upstream.example/%2F", false},
		{"https://upstream.example?key=value", false},
		{"https://upstream.example?", false},
		{"https://upstream.example#", false},
		{"https://upstream.example:0", false},
		{"https://upstream.example:65536", false},
		{"https://[malformed", false},
	}
	// Check all configured origins without sending HTTP requests.
	for _, tc := range cases {
		// Run an independent construction case.
		t.Run(tc.origin, func(t *testing.T) {
			// Construct the frontend using the case URL.
			handler, err := web.NewHandler(tc.origin)
			// Require successful construction only for valid origins.
			if tc.valid && err != nil {
				// Report an unexpected validation error.
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewHandler", Err: err}))
			}
			// Require an error for invalid origins.
			if !tc.valid && err == nil {
				// Report the missing validation error.
				t.Fatal(tserr.NilFailed("NewHandler"))
			}
			// Confirm validation errors never leak credentials or supplied URL text.
			if err != nil && strings.Contains(err.Error(), "secret-pass") {
				// Report leaked sensitive content in the validation error.
				t.Errorf("error leaks supplied credentials: %v", err)
			}
			// Check that construction never returns a partially initialized handler.
			if (handler != nil) != tc.valid {
				// Report a handler outcome inconsistent with validation.
				t.Errorf("handler present = %t, want %t", handler != nil, tc.valid)
			}
		})
	}
}

// TestRunContext verifies configuration and the handoff to the Cloud Run lifecycle runner.
func TestRunContext(t *testing.T) {
	// Simulate a listener failure without opening a socket.
	listenerErr := errors.New("listener failed")
	// Define the shared lifecycle context.
	ctx := context.Background()
	// Cover startup validation, whitespace trimming, success, and runner failure.
	cases := []struct {
		name    string          // The scenario name.
		ctx     context.Context // The lifecycle context.
		origin  string          // The API origin in the environment.
		run     bool            // Whether the lifecycle runner should be invoked.
		wantErr bool            // Whether startup should fail.
		runErr  error           // The simulated lifecycle runner error.
	}{
		{"missing context", nil, "https://upstream.example", false, true, nil},
		{"missing origin", ctx, "", false, true, nil},
		{"invalid origin", ctx, "http://upstream.example", false, true, nil},
		{"valid configuration", ctx, "https://upstream.example", true, false, nil},
		{"trimmed origin", ctx, "  https://upstream.example/ \n", true, false, nil},
		{"listener failed", ctx, "https://upstream.example", true, true, listenerErr},
	}
	// Exercise each case serially because the environment and runner are shared.
	for _, tc := range cases {
		// Run one lifecycle scenario.
		t.Run(tc.name, func(t *testing.T) {
			// Set only the upstream origin, with no frontend credentials.
			t.Setenv("TSCOMMIT_SERVICE_URL", tc.origin)
			// Track whether startup reached the listener.
			ran := false
			// Substitute a runner that checks the handler in process.
			t.Cleanup(web.SetRunServer(func(got context.Context, handler http.Handler, opts ...lpsrv.Option) error {
				// Record invocation and verify cancellation ownership.
				ran = true
				// Ensure the runner receives the original lifecycle context.
				if got != tc.ctx {
					// Report the unexpected context replacement.
					t.Error("runner did not receive the lifecycle context")
				}
				// Ensure server name and request timeout options were passed.
				if len(opts) != 2 {
					// Report unexpected option count passed to the runner.
					t.Errorf("runner options = %d, want 2", len(opts))
				}
				// Request frontend health through the initialized router.
				w := httptest.NewRecorder()
				// Serve the probe in memory.
				handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/web/healthz", nil))
				// Verify the listener would serve the frontend.
				if w.Code != http.StatusOK {
					// Report the unexpected probe result.
					t.Errorf("health status = %d, want 200", w.Code)
				}
				// Return the case's simulated runner outcome.
				return tc.runErr
			}))
			// Start the frontend through the env-configured path.
			err := web.RunContext(tc.ctx)
			// Require the expected error presence.
			if tc.wantErr && err == nil {
				// Report a missing startup failure.
				t.Error(tserr.NilFailed("RunContext"))
			}
			// Check errors on the successful case.
			if !tc.wantErr && err != nil {
				// Report an unexpected startup failure.
				t.Error(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "RunContext", Err: err}))
			}
			// Verify the runner is called only after configuration succeeds.
			if ran != tc.run || (tc.runErr != nil && !errors.Is(err, tc.runErr)) {
				// Report unexpected delegation or runner error handling.
				t.Errorf("runner called = %t, want %t; error = %v, runner error = %v", ran, tc.run, err, tc.runErr)
			}
		})
	}
}
