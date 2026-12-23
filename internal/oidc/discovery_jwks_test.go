// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package oidc_test

// Import packages
import (
	"bytes"           // Import the bytes package for synthetic HTTP response bodies.
	"context"         // Import the context package for cache lookups.
	"crypto/ecdsa"    // Import the crypto/ecdsa package for EC test keys.
	"crypto/ed25519"  // Import the crypto/ed25519 package for Ed25519 test keys.
	"crypto/elliptic" // Import the crypto/elliptic package for EC curve generation.
	"crypto/rand"     // Import the crypto/rand package for generating test key pairs.
	"crypto/rsa"      // Import the crypto/rsa package for RSA test keys.
	"encoding/base64" // Import the encoding/base64 package for JWK coordinate encoding.
	"encoding/json"   // Import the encoding/json package for marshaling JWKS payloads.
	"errors"          // Import the errors package for simulating transport failures.
	"io"              // Import the io package for ReadCloser wrappers.
	"math/big"        // Import the math/big package for encoding RSA exponents.
	"net/http"        // Import the net/http package for synthetic HTTP responses.
	"strings"         // Import the strings package for oversized payloads and error checks.
	"testing"         // Import the testing package for unit tests.
	"time"            // Import the time package for deterministic cache clocks.

	"github.com/thorsphere/tscommit/internal/oidc" // Import the oidc package under test.
	"github.com/thorsphere/tserr"                  // Import the tserr package for assertions.
)

// jsonResponse builds an HTTP response with status and body.
func jsonResponse(status int, body string) *http.Response {
	// Return a synthetic HTTP response backed by an in-memory reader.
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// TestDiscoveryCache verifies metadata fetching, exact issuer matching, URL
// validation, error redaction, and TTL caching.
func TestDiscoveryCache(t *testing.T) {
	// Define a fixed issuer and valid discovery metadata JSON.
	const issuer = "https://id.example.test/pocket"
	validDoc := `{
		"issuer": "https://id.example.test/pocket",
		"authorization_endpoint": "https://id.example.test/authorize",
		"token_endpoint": "https://id.example.test/api/oidc/token",
		"jwks_uri": "https://id.example.test/.well-known/jwks.json"
	}`
	// Define table-driven discovery scenarios.
	cases := []struct {
		name      string          // The scenario name.
		ctx       context.Context // The context passed to Get.
		status    int             // The HTTP status returned by the stub.
		body      string          // The response body returned by the stub.
		sendErr   error           // The transport error returned by the stub.
		wantErr   bool            // Whether discovery should fail.
		wantCalls int             // The expected number of HTTP calls across two Gets.
	}{
		{name: "valid document is cached", ctx: context.Background(), status: http.StatusOK, body: validDoc, wantCalls: 1},
		{name: "nil context rejected", ctx: nil, status: http.StatusOK, body: validDoc, wantErr: true, wantCalls: 0},
		{name: "transport error", ctx: context.Background(), sendErr: errors.New("secret-url-failure"), wantErr: true, wantCalls: 16},
		{name: "non-200 status", ctx: context.Background(), status: http.StatusFound, body: "redirect", wantErr: true, wantCalls: 2},
		{name: "oversized response", ctx: context.Background(), status: http.StatusOK, body: strings.Repeat("a", (1<<20)+1), wantErr: true, wantCalls: 2},
		{name: "invalid JSON", ctx: context.Background(), status: http.StatusOK, body: "{", wantErr: true, wantCalls: 2},
		{name: "issuer mismatch", ctx: context.Background(), status: http.StatusOK, body: strings.Replace(validDoc, issuer, "https://other.example.test", 1), wantErr: true, wantCalls: 2},
		{name: "invalid authorization endpoint", ctx: context.Background(), status: http.StatusOK, body: strings.Replace(validDoc, "https://id.example.test/authorize", "http://id.example.test/authorize", 1), wantErr: true, wantCalls: 2},
		{name: "invalid token endpoint", ctx: context.Background(), status: http.StatusOK, body: strings.Replace(validDoc, "https://id.example.test/api/oidc/token", "http://id.example.test/token", 1), wantErr: true, wantCalls: 2},
		{name: "invalid jwks_uri", ctx: context.Background(), status: http.StatusOK, body: strings.Replace(validDoc, "https://id.example.test/.well-known/jwks.json", "http://id.example.test/jwks", 1), wantErr: true, wantCalls: 2},
	}
	// Run each discovery scenario sequentially because global seams are mutated.
	for _, tc := range cases {
		// Run the scenario in its own subtest.
		t.Run(tc.name, func(t *testing.T) {
			// Track outbound requests made by the cache.
			calls := 0
			// Fix the clock for deterministic TTL behavior.
			now := time.Unix(1700000000, 0)
			// Stub the cache clock and restore it after the subtest.
			t.Cleanup(oidc.SetDiscoveryNow(func() time.Time { return now }))
			// Skip sleeping between transient retry attempts during unit tests.
			t.Cleanup(oidc.SetRetryWait(func(context.Context, time.Duration) error { return nil }))
			// Stub outbound HTTP calls and restore them after the subtest.
			t.Cleanup(oidc.SetSendRequest(func(req *http.Request) (*http.Response, error) {
				// Count each outbound request.
				calls++
				// Verify the well-known suffix was appended without double slashes.
				if req.URL.String() != issuer+"/.well-known/openid-configuration" {
					// Fail on unexpected discovery request URLs.
					t.Errorf("unexpected discovery URL: %s", req.URL.String())
				}
				// Return the configured transport failure if present.
				if tc.sendErr != nil {
					// Return the synthetic error.
					return nil, tc.sendErr
				}
				// Return the configured HTTP response.
				return jsonResponse(tc.status, tc.body), nil
			}))
			// Construct a fresh cache for this subtest.
			cache := oidc.NewTestDiscoveryCache(issuer)
			// Perform the first fetch.
			doc, err := cache.Get(tc.ctx)
			// Assert expected failure behavior.
			if tc.wantErr {
				// Require a non-nil error.
				if err == nil {
					// Fail when an invalid response was accepted.
					t.Fatal(tserr.NilFailed("DiscoveryCache.Get"))
				}
				// Ensure raw transport error text is not leaked.
				if strings.Contains(err.Error(), "secret-url-failure") {
					// Reject leaked internal error details.
					t.Errorf("discovery error leaked underlying failure text")
				}
				// Perform a second call to verify failed results are not cached.
				if _, err := cache.Get(tc.ctx); err == nil {
					// Require the second call to fail as well.
					t.Fatal(tserr.NilFailed("DiscoveryCache.Get second call"))
				}
			} else {
				// Require success for the valid document.
				if err != nil {
					// Fail on unexpected discovery error.
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "DiscoveryCache.Get", Err: err}))
				}
				// Verify the issuer matched.
				if doc.Issuer != issuer {
					// Report issuer mismatch.
					t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "Issuer", Actual: doc.Issuer, Want: issuer}))
				}
				// Call Get again within TTL to verify caching.
				if _, err := cache.Get(tc.ctx); err != nil {
					// Fail if the cached read returned an error.
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "DiscoveryCache.Get cached", Err: err}))
				}
				// Advance past the TTL and verify a refetch occurs.
				now = now.Add(2 * time.Hour)
				// Trigger an expired cache refresh.
				if _, err := cache.Get(tc.ctx); err != nil {
					// Fail if the post-TTL refresh failed.
					t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "DiscoveryCache.Get expired", Err: err}))
				}
				// Expect one initial fetch and one post-TTL refresh.
				if calls != tc.wantCalls+1 {
					// Report unexpected fetch count.
					t.Errorf("calls = %d, want %d", calls, tc.wantCalls+1)
				}
				// Skip the shared call-count assertion below.
				return
			}
			// Verify the expected number of HTTP calls occurred.
			if calls != tc.wantCalls {
				// Report unexpected fetch count.
				t.Errorf("calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}

// TestDiscoveryRetry verifies bounded retry behavior for transient discovery
// failures, non-retryable responses, and canceled retry waits.
func TestDiscoveryRetry(t *testing.T) {
	// Define a fixed issuer and valid discovery metadata JSON.
	const issuer = "https://id.example.test/pocket"
	validDoc := `{
		"issuer": "https://id.example.test/pocket",
		"authorization_endpoint": "https://id.example.test/authorize",
		"token_endpoint": "https://id.example.test/api/oidc/token",
		"jwks_uri": "https://id.example.test/.well-known/jwks.json"
	}`
	// Define retry scenarios across transient and non-transient failures.
	cases := []struct {
		name      string        // The scenario name.
		timeout   time.Duration // The total retry budget (zero uses default 30s).
		statuses  []int         // The HTTP status sequence returned per attempt.
		sendErrs  []error       // Optional transport error sequence returned per attempt.
		waitErr   error         // Optional error returned by retryWait.
		wantErr   bool          // Whether discovery should fail.
		wantCalls int           // The expected total HTTP calls.
		wantWaits int           // The expected number of retry waits.
	}{
		{
			name:      "succeeds after two transient 502/503 responses",
			statuses:  []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusOK},
			wantCalls: 3,
			wantWaits: 2,
		},
		{
			name:      "succeeds after transient transport error",
			sendErrs:  []error{errors.New("dial timeout"), nil},
			statuses:  []int{0, http.StatusOK},
			wantCalls: 2,
			wantWaits: 1,
		},
		{
			name:      "fails after exhausting 5s budget on 503 responses",
			timeout:   5 * time.Second,
			statuses:  []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
			wantErr:   true,
			wantCalls: 3,
			wantWaits: 2,
		},
		{
			name:      "single attempt when 1s budget leaves no room for backoff",
			timeout:   1 * time.Second,
			statuses:  []int{http.StatusServiceUnavailable},
			wantErr:   true,
			wantCalls: 1,
			wantWaits: 0,
		},
		{
			name:      "does not retry 404 client error",
			statuses:  []int{http.StatusNotFound},
			wantErr:   true,
			wantCalls: 1,
			wantWaits: 0,
		},
		{
			name:      "does not retry refused redirect error",
			sendErrs:  []error{http.ErrUseLastResponse},
			wantErr:   true,
			wantCalls: 1,
			wantWaits: 0,
		},
		{
			name:      "stops retrying when wait is canceled",
			statuses:  []int{http.StatusBadGateway, http.StatusOK},
			waitErr:   context.Canceled,
			wantErr:   true,
			wantCalls: 1,
			wantWaits: 1,
		},
	}
	// Run each retry scenario sequentially because global seams are mutated.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			waits := 0
			t.Cleanup(oidc.SetRetryWait(func(context.Context, time.Duration) error {
				waits++
				return tc.waitErr
			}))
			t.Cleanup(oidc.SetSendRequest(func(_ *http.Request) (*http.Response, error) {
				idx := calls
				calls++
				if idx < len(tc.sendErrs) && tc.sendErrs[idx] != nil {
					return nil, tc.sendErrs[idx]
				}
				status := tc.statuses[idx]
				return jsonResponse(status, validDoc), nil
			}))
			cache := oidc.NewTestDiscoveryCache(issuer)
			if tc.timeout > 0 {
				cache = oidc.NewTestDiscoveryCacheWithTimeout(issuer, tc.timeout)
			}
			_, err := cache.Get(context.Background())
			if tc.wantErr && err == nil {
				t.Fatal(tserr.NilFailed("DiscoveryCache.Get"))
			}
			if !tc.wantErr && err != nil {
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "DiscoveryCache.Get", Err: err}))
			}
			if calls != tc.wantCalls {
				t.Errorf("calls = %d, want %d", calls, tc.wantCalls)
			}
			if waits != tc.wantWaits {
				t.Errorf("waits = %d, want %d", waits, tc.wantWaits)
			}
		})
	}
}

// buildTestJWKS creates a JWKS JSON document containing RSA, ECDSA (P-256/P-384/P-521),
// Ed25519 keys, plus skipped entries to verify filtering.
func buildTestJWKS(t *testing.T) (string, *rsa.PrivateKey, *ecdsa.PrivateKey, *ecdsa.PrivateKey, *ecdsa.PrivateKey, ed25519.PrivateKey) {
	// Mark this as a test helper.
	t.Helper()
	// Generate a 2048-bit RSA key pair.
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	// Stop immediately on key generation failure.
	if err != nil {
		// Report RSA key generation error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "rsa.GenerateKey", Err: err}))
	}
	// Generate P-256, P-384, and P-521 ECDSA key pairs.
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	// Stop on failure.
	if err != nil {
		// Report P-256 key generation error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P256)", Err: err}))
	}
	// Generate P-384 ECDSA key pair.
	p384Priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	// Stop on failure.
	if err != nil {
		// Report P-384 key generation error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P384)", Err: err}))
	}
	// Generate P-521 ECDSA key pair.
	p521Priv, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	// Stop on failure.
	if err != nil {
		// Report P-521 key generation error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P521)", Err: err}))
	}
	// Generate an Ed25519 key pair.
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	// Stop on failure.
	if err != nil {
		// Report Ed25519 key generation error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ed25519.GenerateKey", Err: err}))
	}
	// Helper to encode big-endian integers without padding.
	enc := base64.RawURLEncoding.EncodeToString
	// Assemble the JWKS document with supported keys and ignored entries.
	payload := map[string]any{
		"keys": []map[string]string{
			{"kty": "RSA", "kid": "rsa-1", "use": "sig", "n": enc(rsaPriv.PublicKey.N.Bytes()), "e": enc(big.NewInt(int64(rsaPriv.PublicKey.E)).Bytes())},
			{"kty": "EC", "kid": "p256-1", "use": "sig", "crv": "P-256", "x": enc(p256Priv.PublicKey.X.Bytes()), "y": enc(p256Priv.PublicKey.Y.Bytes())},
			{"kty": "EC", "kid": "p384-1", "use": "sig", "crv": "P-384", "x": enc(p384Priv.PublicKey.X.Bytes()), "y": enc(p384Priv.PublicKey.Y.Bytes())},
			{"kty": "EC", "kid": "p521-1", "use": "sig", "crv": "P-521", "x": enc(p521Priv.PublicKey.X.Bytes()), "y": enc(p521Priv.PublicKey.Y.Bytes())},
			{"kty": "OKP", "kid": "ed-1", "use": "sig", "crv": "Ed25519", "x": enc(edPub)},
			{"kty": "RSA", "kid": "", "use": "sig"},
			{"kty": "RSA", "kid": "enc-1", "use": "enc"},
			{"kty": "oct", "kid": "sym-1", "use": "sig"},
		},
	}
	// Marshal the JWKS document to JSON.
	raw, err := json.Marshal(payload)
	// Stop on marshal failure.
	if err != nil {
		// Report marshal error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "json.Marshal", Err: err}))
	}
	// Return the JWKS JSON and all generated private keys.
	return string(raw), rsaPriv, p256Priv, p384Priv, p521Priv, edPriv
}

// TestJWKSCache verifies parsing of RSA/EC/OKP keys, caching, empty kid rejection,
// rate-limited refresh on unknown kid, and key rotation.
func TestJWKSCache(t *testing.T) {
	// Generate the initial JWKS document.
	jwksJSON, _, _, _, _, _ := buildTestJWKS(t)
	// Generate a rotated Ed25519 key for the second JWKS response.
	rotPub, _, err := ed25519.GenerateKey(rand.Reader)
	// Stop on key generation error.
	if err != nil {
		// Report Ed25519 key generation failure.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ed25519.GenerateKey", Err: err}))
	}
	// Encode the rotated JWKS response.
	rotJSON := `{"keys":[{"kty":"OKP","kid":"ed-2","use":"sig","crv":"Ed25519","x":"` + base64.RawURLEncoding.EncodeToString(rotPub) + `"}]}`
	// Track requests and current response payload.
	calls := 0
	currentBody := jwksJSON
	// Fix the clock for deterministic rate-limit tests.
	now := time.Unix(1700000000, 0)
	// Stub the clock and HTTP transport.
	t.Cleanup(oidc.SetDiscoveryNow(func() time.Time { return now }))
	t.Cleanup(oidc.SetSendRequest(func(_ *http.Request) (*http.Response, error) {
		// Count each JWKS fetch.
		calls++
		// Return the active JWKS payload.
		return jsonResponse(http.StatusOK, currentBody), nil
	}))
	// Create a fresh JWKS cache.
	cache := oidc.NewTestJWKSCache()
	const jwksURI = "https://id.example.test/.well-known/jwks.json"
	// Reject empty kid without touching the network.
	if _, err := cache.Lookup(context.Background(), jwksURI, ""); err == nil {
		// Require empty kid to fail.
		t.Fatal(tserr.NilFailed("JWKSCache.Lookup empty kid"))
	}
	// Verify all supported key types parse and are cached across lookups.
	for _, kid := range []string{"rsa-1", "p256-1", "p384-1", "p521-1", "ed-1"} {
		// Look up each supported key identifier.
		key, err := cache.Lookup(context.Background(), jwksURI, kid)
		// Require lookup success.
		if err != nil {
			// Report lookup failure.
			t.Fatalf("Lookup(%q) unexpected error: %v", kid, err)
		}
		// Require a non-nil public key.
		if key.Pub == nil {
			// Fail on missing parsed public key.
			t.Errorf("Lookup(%q) returned nil public key", kid)
		}
	}
	// All five lookups must share the single initial fetch.
	if calls != 1 {
		// Report unexpected JWKS fetch count.
		t.Errorf("calls = %d, want 1", calls)
	}
	// Switch the server to the rotated JWKS but stay inside the rate-limit gap.
	currentBody = rotJSON
	// Lookup of the unknown kid inside the 30s gap must not trigger a forced refresh.
	if _, err := cache.Lookup(context.Background(), jwksURI, "ed-2"); err == nil {
		// Require failure while rate-limited.
		t.Fatal(tserr.NilFailed("JWKSCache.Lookup rate-limited unknown kid"))
	}
	// Confirm no extra HTTP request was issued inside the gap.
	if calls != 1 {
		// Report rate-limit bypass.
		t.Errorf("calls during rate-limit gap = %d, want 1", calls)
	}
	// Advance past the 30s refresh gap and retry the unknown kid.
	now = now.Add(31 * time.Second)
	// Lookup should now refresh the JWKS and find the rotated key.
	if _, err := cache.Lookup(context.Background(), jwksURI, "ed-2"); err != nil {
		// Report failed key rotation lookup.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "JWKSCache.Lookup rotated", Err: err}))
	}
	// Confirm exactly one forced refresh occurred.
	if calls != 2 {
		// Report unexpected fetch count after rotation.
		t.Errorf("calls after rotation = %d, want 2", calls)
	}
	// Ensure skipped entries cannot be looked up.
	if _, err := cache.Lookup(context.Background(), jwksURI, "enc-1"); err == nil {
		// Require encryption-only key to be absent.
		t.Fatal(tserr.NilFailed("JWKSCache.Lookup enc key"))
	}
}

// TestJWKSCacheInvalidEntries verifies invalid JWKS responses are rejected safely.
func TestJWKSCacheInvalidEntries(t *testing.T) {
	// Define invalid JWKS JSON payloads.
	cases := []struct {
		name string // The scenario name.
		body string // The JWKS JSON body.
	}{
		{name: "malformed JSON", body: "{"},
		{name: "empty keys", body: `{"keys":[]}`},
		{name: "unsupported curve", body: `{"keys":[{"kty":"EC","kid":"bad","crv":"P-224","x":"AQ","y":"AQ"}]}`},
		{name: "EC point off curve", body: `{"keys":[{"kty":"EC","kid":"bad","crv":"P-256","x":"AQ","y":"Ag"}]}`},
		{name: "RSA weak modulus", body: `{"keys":[{"kty":"RSA","kid":"bad","n":"AQAB","e":"AQAB"}]}`},
		{name: "RSA even exponent", body: `{"keys":[{"kty":"RSA","kid":"bad","n":"` + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 256)) + `","e":"Ag"}]}`},
		{name: "OKP unsupported curve", body: `{"keys":[{"kty":"OKP","kid":"bad","crv":"X25519","x":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + `"}]}`},
		{name: "OKP wrong length", body: `{"keys":[{"kty":"OKP","kid":"bad","crv":"Ed25519","x":"AQAB"}]}`},
	}
	// Run each invalid JWKS scenario.
	for _, tc := range cases {
		// Run in an isolated subtest.
		t.Run(tc.name, func(t *testing.T) {
			// Stub the outbound HTTP response.
			t.Cleanup(oidc.SetSendRequest(func(_ *http.Request) (*http.Response, error) {
				// Return the invalid JWKS payload.
				return jsonResponse(http.StatusOK, tc.body), nil
			}))
			// Attempt a lookup against a fresh cache.
			cache := oidc.NewTestJWKSCache()
			if _, err := cache.Lookup(context.Background(), "https://id.example.test/jwks", "bad"); err == nil {
				// Require invalid JWKS payloads to fail closed.
				t.Fatal(tserr.NilFailed("JWKSCache.Lookup invalid JWKS"))
			}
		})
	}
}
