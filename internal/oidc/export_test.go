// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package oidc

// Import packages
import (
	"context"  // Import the context package for cache lookups in tests.
	"crypto"   // Import the crypto package for public key types.
	"net/http" // Import the net/http package for stubbing outbound HTTP requests.
	"time"     // Import the time package for deterministic cache timing.
)

// SetSendRequest replaces the outbound HTTP function and returns a restore callback.
func SetSendRequest(fn func(*http.Request) (*http.Response, error)) func() {
	// Save the previous transport hook so tests can restore it safely.
	prev := sendRequest
	// Install the test stub.
	sendRequest = fn
	// Return a cleanup function restoring the prior hook.
	return func() {
		// Restore the original outbound HTTP hook.
		sendRequest = prev
	}
}

// SetDiscoveryNow replaces the cache clock function and returns a restore callback.
func SetDiscoveryNow(fn func() time.Time) func() {
	// Save the previous clock hook so tests can restore it safely.
	prev := discoveryNow
	// Install the deterministic test clock.
	discoveryNow = fn
	// Return a cleanup function restoring the prior clock.
	return func() {
		// Restore the original clock function.
		discoveryNow = prev
	}
}

// SetRetryWait replaces the transient fetch retry wait function and returns a restore callback.
func SetRetryWait(fn func(context.Context, time.Duration) error) func() {
	// Save the previous wait hook so tests can restore it safely.
	prev := retryWait
	// Install the test wait stub.
	retryWait = fn
	// Return a cleanup function restoring the prior wait hook.
	return func() {
		// Restore the original wait function.
		retryWait = prev
	}
}

// TestDiscoveryDoc exposes validated discovery metadata for external tests.
type TestDiscoveryDoc struct {
	Issuer                string // The advertised issuer identifier.
	AuthorizationEndpoint string // The authorization endpoint URL.
	TokenEndpoint         string // The token endpoint URL.
	JWKSURI               string // The JWKS URI.
}

// TestDiscoveryCache exposes discoveryCache operations to external tests.
type TestDiscoveryCache struct {
	inner *discoveryCache // The underlying discovery cache under test.
}

// NewTestDiscoveryCache constructs a discovery cache wrapper for issuerURL.
func NewTestDiscoveryCache(issuerURL string) *TestDiscoveryCache {
	// Wrap a new internal discovery cache using the default HTTP timeout.
	return &TestDiscoveryCache{inner: newDiscoveryCache(issuerURL, defaultHTTPTimeout)}
}

// NewTestDiscoveryCacheWithTimeout constructs a discovery cache wrapper for issuerURL with timeout.
func NewTestDiscoveryCacheWithTimeout(issuerURL string, timeout time.Duration) *TestDiscoveryCache {
	// Wrap a new internal discovery cache using the caller-supplied budget.
	return &TestDiscoveryCache{inner: newDiscoveryCache(issuerURL, timeout)}
}

// Get fetches or returns cached discovery metadata.
func (c *TestDiscoveryCache) Get(ctx context.Context) (TestDiscoveryDoc, error) {
	// Delegate to the internal cache get method.
	doc, err := c.inner.get(ctx)
	// Propagate any fetch or validation error.
	if err != nil {
		// Return an empty doc alongside the error.
		return TestDiscoveryDoc{}, err
	}
	// Copy validated metadata fields into the exported test struct.
	return TestDiscoveryDoc{
		Issuer:                doc.Issuer,
		AuthorizationEndpoint: doc.AuthorizationEndpoint,
		TokenEndpoint:         doc.TokenEndpoint,
		JWKSURI:               doc.JWKSURI,
	}, nil
}

// TestJWKKey exposes a parsed JWK public key and optional alg restriction to external tests.
type TestJWKKey struct {
	Pub crypto.PublicKey // The parsed standard library public key.
	Alg string           // The optional algorithm constraint declared by the JWK.
}

// TestJWKSCache exposes jwksCache operations to external tests.
type TestJWKSCache struct {
	inner *jwksCache // The underlying JWKS cache under test.
}

// NewTestJWKSCache constructs a JWKS cache wrapper for external tests.
func NewTestJWKSCache() *TestJWKSCache {
	// Wrap a new internal JWKS cache using the default HTTP timeout.
	return &TestJWKSCache{inner: newJWKSCache(defaultHTTPTimeout)}
}

// Lookup retrieves the cached or fetched signing key for kid.
func (c *TestJWKSCache) Lookup(ctx context.Context, jwksURI, kid string) (TestJWKKey, error) {
	// Delegate to the internal cache lookup method.
	key, err := c.inner.lookup(ctx, jwksURI, kid)
	// Propagate any lookup error.
	if err != nil {
		// Return an empty key alongside the error.
		return TestJWKKey{}, err
	}
	// Return the exported test representation of the key.
	return TestJWKKey{Pub: key.pub, Alg: key.alg}, nil
}

// VerifyIDToken exposes verifyIDToken to external tests.
func VerifyIDToken(rawToken string, key TestJWKKey, issuer, clientID, nonce string, now time.Time) (string, error) {
	// Delegate directly to the internal verifier.
	return verifyIDToken(rawToken, jwksKey{pub: key.Pub, alg: key.Alg}, issuer, clientID, nonce, now)
}

// SetNow replaces the cookie clock seam and returns a restore callback.
func SetNow(fn func() time.Time) func() {
	// Save the previous clock function so tests can restore it safely.
	prev := now
	// Install the deterministic test clock.
	now = fn
	// Return a cleanup function restoring the original clock.
	return func() {
		// Restore the original clock function.
		now = prev
	}
}

// SetRandRead replaces the randomness seam and returns a restore callback.
func SetRandRead(fn func([]byte) (int, error)) func() {
	// Save the previous randomness function so tests can restore it safely.
	prev := randRead
	// Install the test randomness hook.
	randRead = fn
	// Return a cleanup function restoring the original randomness hook.
	return func() {
		// Restore the original randomness function.
		randRead = prev
	}
}

// TestTxPayload exposes txPayload fields to external cookie tests.
type TestTxPayload struct {
	State        string // The CSRF state parameter.
	Nonce        string // The ID token nonce.
	CodeVerifier string // The PKCE S256 verifier.
	Exp          int64  // The Unix expiration timestamp.
}

// TestCookieCodec exposes cookieCodec operations to external tests.
type TestCookieCodec struct {
	inner *cookieCodec // The underlying cookie codec under test.
}

// NewTestCookieCodec constructs a cookie codec wrapper for external tests.
func NewTestCookieCodec(sessionSecret string, secure bool, sessionTTL time.Duration) (*TestCookieCodec, error) {
	// Delegate to the internal constructor.
	codec, err := newCookieCodec(sessionSecret, secure, sessionTTL)
	// Propagate validation errors.
	if err != nil {
		// Return a nil wrapper alongside the error.
		return nil, err
	}
	// Wrap the initialized codec.
	return &TestCookieCodec{inner: codec}, nil
}

// KeysDistinct reports whether the derived transaction and session keys differ.
func (c *TestCookieCodec) KeysDistinct() bool {
	// Compare both 32-byte derived keys byte by byte.
	if len(c.inner.txKey) != len(c.inner.sessionKey) {
		return true
	}
	for i := range c.inner.txKey {
		if c.inner.txKey[i] != c.inner.sessionKey[i] {
			return true
		}
	}
	return false
}

// EncodeTxCookie encrypts and returns a login transaction cookie.
func (c *TestCookieCodec) EncodeTxCookie(p TestTxPayload) (*http.Cookie, error) {
	// Delegate to the internal encoder.
	return c.inner.encodeTxCookie(txPayload{
		State:        p.State,
		Nonce:        p.Nonce,
		CodeVerifier: p.CodeVerifier,
		Exp:          p.Exp,
	})
}

// DecodeTxCookie decrypts and validates the login transaction cookie from r.
func (c *TestCookieCodec) DecodeTxCookie(r *http.Request) (TestTxPayload, error) {
	// Delegate to the internal decoder.
	p, err := c.inner.decodeTxCookie(r)
	// Propagate decryption or validation errors.
	if err != nil {
		// Return a zero payload alongside the error.
		return TestTxPayload{}, err
	}
	// Copy fields into the exported test struct.
	return TestTxPayload{
		State:        p.State,
		Nonce:        p.Nonce,
		CodeVerifier: p.CodeVerifier,
		Exp:          p.Exp,
	}, nil
}

// ClearTxCookie returns an expired login transaction cookie.
func (c *TestCookieCodec) ClearTxCookie() *http.Cookie {
	// Delegate to the internal clearer.
	return c.inner.clearTxCookie()
}

// EncodeSessionCookie signs and returns a session cookie for sub.
func (c *TestCookieCodec) EncodeSessionCookie(sub string) (*http.Cookie, error) {
	// Delegate to the internal encoder.
	return c.inner.encodeSessionCookie(sub)
}

// DecodeSessionCookie verifies and returns the subject claim from r.
func (c *TestCookieCodec) DecodeSessionCookie(r *http.Request) (string, error) {
	// Delegate to the internal decoder.
	return c.inner.decodeSessionCookie(r)
}

// ClearSessionCookie returns an expired session cookie.
func (c *TestCookieCodec) ClearSessionCookie() *http.Cookie {
	// Delegate to the internal clearer.
	return c.inner.clearSessionCookie()
}
