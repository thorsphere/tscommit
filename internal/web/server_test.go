// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web_test

// Import packages
import (
	"context"           // Import the context package for lifecycle tests.
	"crypto/hmac"       // Import the crypto/hmac package for minting test session cookies.
	"crypto/sha256"     // Import the crypto/sha256 package for test session signatures.
	"encoding/base64"   // Import the encoding/base64 package for test session cookies.
	"encoding/json"     // Import the encoding/json package for test session payloads.
	"errors"            // Import the errors package for a simulated listener failure.
	"net/http"          // Import the net/http package for handler types and statuses.
	"net/http/httptest" // Import the net/http/httptest package for checking the startup handler.
	"strings"           // Import the strings package for verifying error sanitization.
	"testing"           // Import the testing package for table-driven cases.
	"time"              // Import the time package for test session expiration timestamps.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for the runtime options type.
	"github.com/thorsphere/tscommit/internal/web" // Import the web package and lifecycle seam.
	"github.com/thorsphere/tserr"                 // Import the tserr package for assertions.
	"github.com/thorsphere/tsoidc"                // Import the tsoidc package for authenticator construction.
)

// Shared test constants for the frontend's server-side token and OIDC configuration.
const (
	testAPIToken      = "server-side-test-token"
	testIssuerURL     = "https://id.example.test"
	testClientID      = "tscommit-web"
	testClientSecret  = "oidc-test-client-secret"
	testRedirectURL   = "https://web.example.test/id/callback"
	testSessionSecret = "0123456789abcdef0123456789abcdef"
)

// newTestAuthenticator returns a valid HTTPS OIDC authenticator for web tests.
func newTestAuthenticator(t *testing.T) *tsoidc.Authenticator {
	t.Helper()
	auth, err := tsoidc.NewAuthenticator(tsoidc.Config{
		IssuerURL:     testIssuerURL,
		ClientID:      testClientID,
		ClientSecret:  testClientSecret,
		RedirectURL:   testRedirectURL,
		SessionSecret: testSessionSecret,
		SessionTTL:    time.Hour,
	})
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "tsoidc.NewAuthenticator", Err: err}))
	}
	return auth
}

// newTestSessionCookie mints a signed __Host-tsoidc_session cookie matching
// github.com/thorsphere/tsoidc so web handler tests stay in-process with no sockets.
func newTestSessionCookie(t *testing.T, sub string) *http.Cookie {
	t.Helper()
	keyMAC := hmac.New(sha256.New, []byte(testSessionSecret))
	keyMAC.Write([]byte("tsoidc-session-v1"))
	key := keyMAC.Sum(nil)

	raw, err := json.Marshal(struct {
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}{
		Sub: sub,
		Exp: time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "json.Marshal session", Err: err}))
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sigMAC := hmac.New(sha256.New, key)
	sigMAC.Write([]byte("__Host-tsoidc_session."))
	sigMAC.Write([]byte(payload))
	return &http.Cookie{
		Name:  "__Host-tsoidc_session",
		Value: payload + "." + base64.RawURLEncoding.EncodeToString(sigMAC.Sum(nil)),
	}
}

// setValidWebEnv populates all environment variables required by web.RunContext.
func setValidWebEnv(t *testing.T) {
	t.Helper()
	t.Setenv("TSCOMMIT_SERVICE_URL", "https://upstream.example")
	t.Setenv("API_TOKEN", testAPIToken)
	t.Setenv("OIDC_ISSUER_URL", testIssuerURL)
	t.Setenv("OIDC_CLIENT_ID", testClientID)
	t.Setenv("OIDC_CLIENT_SECRET", testClientSecret)
	t.Setenv("OIDC_REDIRECT_URL", testRedirectURL)
	t.Setenv("OIDC_SESSION_SECRET", testSessionSecret)
}

// TestNewHandler validates API origin, API token, and OIDC authenticator checks.
func TestNewHandler(t *testing.T) {
	auth := newTestAuthenticator(t)
	// Cover supported origins, case normalization, port bounds, and disallowed URL components.
	cases := []struct {
		origin string                // The configured API origin.
		token  string                // The configured server-side API bearer token.
		auth   *tsoidc.Authenticator // The configured OIDC authenticator.
		valid  bool                  // Whether startup should accept the configuration.
	}{
		{"https://upstream.example/", testAPIToken, auth, true},
		{"https://upstream.example:443", testAPIToken, auth, true},
		{"HTTPS://upstream.example", testAPIToken, auth, true},
		{"http://127.0.0.1:8081", testAPIToken, auth, true},
		{"http://localhost:8081", testAPIToken, auth, true},
		{"HTTP://LOCALHOST:8081", testAPIToken, auth, true},
		{"http://[::1]:8081", testAPIToken, auth, true},
		{"", testAPIToken, auth, false},
		{"https://upstream.example", "", auth, false},
		{"https://upstream.example", "invalid token", auth, false},
		{"https://upstream.example", testAPIToken, nil, false},
		{"http://upstream.example", testAPIToken, auth, false},
		{"http://localhost.example", testAPIToken, auth, false},
		{"ftp://upstream.example", testAPIToken, auth, false},
		{"https:upstream.example", testAPIToken, auth, false},
		{"https://user:secret-pass@upstream.example", testAPIToken, auth, false},
		{"https://upstream.example/api", testAPIToken, auth, false},
		{"https://upstream.example/%2F", testAPIToken, auth, false},
		{"https://upstream.example?key=value", testAPIToken, auth, false},
		{"https://upstream.example?", testAPIToken, auth, false},
		{"https://upstream.example#", testAPIToken, auth, false},
		{"https://upstream.example:0", testAPIToken, auth, false},
		{"https://upstream.example:65536", testAPIToken, auth, false},
		{"https://[malformed", testAPIToken, auth, false},
	}
	// Check all configured origins without sending HTTP requests.
	for _, tc := range cases {
		// Run an independent construction case.
		t.Run(tc.origin+"/"+tc.token, func(t *testing.T) {
			// Construct the frontend using the case settings.
			handler, err := web.NewHandler(tc.origin, tc.token, tc.auth)
			// Require successful construction only for valid settings.
			if tc.valid && err != nil {
				// Report an unexpected validation error.
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "NewHandler", Err: err}))
			}
			// Require an error for invalid settings.
			if !tc.valid && err == nil {
				// Report the missing validation error.
				t.Fatal(tserr.NilFailed("NewHandler"))
			}
			// Confirm validation errors never leak credentials or supplied URL text.
			if err != nil && (strings.Contains(err.Error(), "secret-pass") || strings.Contains(err.Error(), "invalid token")) {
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
		envKey  string          // Optional env var to override.
		envVal  string          // Replacement value for envKey.
		run     bool            // Whether the lifecycle runner should be invoked.
		wantErr bool            // Whether startup should fail.
		runErr  error           // The simulated lifecycle runner error.
	}{
		{"missing context", nil, "", "", false, true, nil},
		{"missing origin", ctx, "TSCOMMIT_SERVICE_URL", "", false, true, nil},
		{"invalid origin", ctx, "TSCOMMIT_SERVICE_URL", "http://upstream.example", false, true, nil},
		{"missing API_TOKEN", ctx, "API_TOKEN", "", false, true, nil},
		{"invalid API_TOKEN", ctx, "API_TOKEN", "bad token", false, true, nil},
		{"missing OIDC_ISSUER_URL", ctx, "OIDC_ISSUER_URL", "", false, true, nil},
		{"missing OIDC_CLIENT_ID", ctx, "OIDC_CLIENT_ID", "", false, true, nil},
		{"missing OIDC_CLIENT_SECRET", ctx, "OIDC_CLIENT_SECRET", "", false, true, nil},
		{"missing OIDC_REDIRECT_URL", ctx, "OIDC_REDIRECT_URL", "", false, true, nil},
		{"short OIDC_SESSION_SECRET", ctx, "OIDC_SESSION_SECRET", "too-short", false, true, nil},
		{"valid configuration", ctx, "", "", true, false, nil},
		{"trimmed origin", ctx, "TSCOMMIT_SERVICE_URL", "  https://upstream.example/ \n", true, false, nil},
		{"listener failed", ctx, "", "", true, true, listenerErr},
	}
	// Exercise each case serially because the environment and runner are shared.
	for _, tc := range cases {
		// Run one lifecycle scenario.
		t.Run(tc.name, func(t *testing.T) {
			// Populate a valid baseline environment before applying the case override.
			setValidWebEnv(t)
			if tc.envKey != "" {
				t.Setenv(tc.envKey, tc.envVal)
			}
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
