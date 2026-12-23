// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package oidc_test

// Import packages
import (
	"strings" // Import the strings package for redaction checks and test secrets.
	"testing" // Import the testing package for environment-isolated subtests.
	"time"    // Import the time package for validating the default lifetime.

	"github.com/thorsphere/tscommit/internal/oidc" // Import the oidc package under test.
	"github.com/thorsphere/tserr"                  // Import the tserr package for test assertions.
)

// TestConfigFromEnv verifies required settings, URL validation, and diagnostic redaction.
func TestConfigFromEnv(t *testing.T) {
	// Define valid values with paths and credentials whose bytes must be preserved.
	base := oidc.Config{
		IssuerURL:     "https://id.example.test:8443/pocket/",
		ClientID:      "test-client-id",
		ClientSecret:  " test-client-secret ",
		RedirectURL:   "https://web.example.test/id/callback",
		SessionSecret: strings.Repeat("é", 16),
		SessionTTL:    8 * time.Hour,
		HTTPTimeout:   15 * time.Second,
	}
	// Set a known-good environment shared by all cases.
	t.Setenv("OIDC_ISSUER_URL", base.IssuerURL)
	t.Setenv("OIDC_CLIENT_ID", base.ClientID)
	t.Setenv("OIDC_CLIENT_SECRET", base.ClientSecret)
	t.Setenv("OIDC_REDIRECT_URL", base.RedirectURL)
	t.Setenv("OIDC_SESSION_SECRET", base.SessionSecret)
	// Define accepted overrides and rejected values for all configuration fields.
	cases := []struct {
		name  string // The scenario name.
		field string // The environment variable to override, if any.
		value string // The replacement environment value.
		valid bool   // Whether the settings should be accepted.
	}{
		{name: "HTTPS paths and a 32-byte secret", valid: true},
		{name: "uppercase scheme and loopback hostname", field: "OIDC_ISSUER_URL", value: "HTTP://LOCALHOST:65535/pocket", valid: true},
		{name: "IPv4 loopback", field: "OIDC_REDIRECT_URL", value: "http://127.0.0.1:1/id/callback", valid: true},
		{name: "IPv6 loopback", field: "OIDC_REDIRECT_URL", value: "http://[::1]/id/callback", valid: true},
		{name: "missing issuer", field: "OIDC_ISSUER_URL"},
		{name: "blank client ID", field: "OIDC_CLIENT_ID", value: " \t"},
		{name: "missing client secret", field: "OIDC_CLIENT_SECRET"},
		{name: "missing redirect", field: "OIDC_REDIRECT_URL"},
		{name: "missing session secret", field: "OIDC_SESSION_SECRET"},
		{name: "short session secret", field: "OIDC_SESSION_SECRET", value: strings.Repeat("a", 31)},
		{name: "remote HTTP", field: "OIDC_ISSUER_URL", value: "http://id.example.test"},
		{name: "lookalike loopback", field: "OIDC_ISSUER_URL", value: "http://localhost.example.test"},
		{name: "unsupported scheme", field: "OIDC_ISSUER_URL", value: "ftp://localhost"},
		{name: "relative URL", field: "OIDC_REDIRECT_URL", value: "//web.example.test/id/callback"},
		{name: "opaque URL", field: "OIDC_ISSUER_URL", value: "https:private"},
		{name: "empty host", field: "OIDC_REDIRECT_URL", value: "https:///id/callback"},
		{name: "embedded credentials", field: "OIDC_ISSUER_URL", value: "https://user:private-password@id.example.test"},
		{name: "query", field: "OIDC_REDIRECT_URL", value: "https://web.example.test/id/callback?token=private-query"},
		{name: "empty query", field: "OIDC_ISSUER_URL", value: "https://id.example.test?"},
		{name: "empty fragment", field: "OIDC_ISSUER_URL", value: "https://id.example.test#"},
		{name: "malformed escape", field: "OIDC_REDIRECT_URL", value: "https://web.example.test/private%zz"},
		{name: "unescaped space", field: "OIDC_REDIRECT_URL", value: "https://web.example.test/auth callback"},
		{name: "empty port", field: "OIDC_ISSUER_URL", value: "https://id.example.test:"},
		{name: "zero port", field: "OIDC_ISSUER_URL", value: "https://id.example.test:0"},
		{name: "out-of-range port", field: "OIDC_REDIRECT_URL", value: "https://web.example.test:65536/id/callback"},
		{name: "custom HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "30", valid: true},
		{name: "blank HTTP timeout uses default", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "  ", valid: true},
		{name: "min HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "1", valid: true},
		{name: "max HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "300", valid: true},
		{name: "non-numeric HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "private-timeout"},
		{name: "zero HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "0"},
		{name: "negative HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "-5"},
		{name: "out-of-range HTTP timeout", field: "OIDC_HTTP_TIMEOUT_SECONDS", value: "301"},
	}
	// Check each scenario with an independently restored environment.
	for _, tc := range cases {
		// Run the scenario without parallel environment mutation.
		t.Run(tc.name, func(t *testing.T) {
			// Override only the variable being tested.
			if tc.field != "" {
				// Restore the base value on subtest exit.
				t.Setenv(tc.field, tc.value)
			}
			// Load settings through the public entry point.
			got, err := oidc.ConfigFromEnv()
			// Check successful loads for exact value preservation.
			if tc.valid {
				// Require successful validation before comparing configuration.
				if err != nil {
					// Report the unexpected validation failure.
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ConfigFromEnv", Err: err}))
				}
				// Start with the base settings and apply the expected URL override.
				want := base
				// Select the field overridden by this valid case.
				switch tc.field {
				case "OIDC_ISSUER_URL":
					// Keep the issuer identifier exactly as configured.
					want.IssuerURL = tc.value
				case "OIDC_REDIRECT_URL":
					// Keep the callback URL exactly as configured.
					want.RedirectURL = tc.value
				case "OIDC_HTTP_TIMEOUT_SECONDS":
					// Apply custom seconds overrides; blank keeps the 15-second default.
					if tc.value == "30" {
						want.HTTPTimeout = 30 * time.Second
					} else if tc.value == "1" {
						want.HTTPTimeout = time.Second
					} else if tc.value == "300" {
						want.HTTPTimeout = 300 * time.Second
					}
				}
				// Compare configuration without dumping credentials.
				if got != want {
					// Report the composite mismatch without exposing settings.
					t.Errorf("ConfigFromEnv did not preserve the expected settings and session lifetime")
				}
				// Skip the rejection assertions for accepted cases.
				return
			}
			// Require an error and no partially loaded configuration.
			if err == nil {
				// Stop before inspecting a nil error.
				t.Fatal(tserr.NilFailed("ConfigFromEnv"))
			}
			// Verify failure never returns loaded settings.
			if got != (oidc.Config{}) {
				// Avoid printing any partially loaded credentials.
				t.Errorf("ConfigFromEnv returned nonzero settings on failure")
			}
			// Identify the failing setting without disclosing its value or other settings.
			if text := err.Error(); !strings.Contains(text, tc.field) ||
				(len(strings.TrimSpace(tc.value)) > 1 && strings.Contains(text, tc.value)) ||
				strings.Contains(text, "private") || strings.Contains(text, strings.TrimSpace(base.ClientSecret)) ||
				strings.Contains(text, base.SessionSecret) || strings.Contains(text, base.IssuerURL) || strings.Contains(text, base.RedirectURL) {
				// Report the diagnostic contract without printing the diagnostic.
				t.Errorf("configuration error must name %s without exposing environment values", tc.field)
			}
		})
	}
}
