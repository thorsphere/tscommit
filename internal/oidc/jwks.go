// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// jwks.go fetches, parses, and caches OpenID Provider JSON Web Key Sets (RSA,
// ECDSA P-256/P-384/P-521, and Ed25519) with TTL expiry and rate-limited
// forced refreshes on unknown key IDs to support key rotation.

package oidc

// Import packages
import (
	"context"         // Import the context package for JWKS fetch cancellation.
	"crypto"          // Import the crypto package for the generic PublicKey interface.
	"crypto/ecdsa"    // Import the crypto/ecdsa package for ECDSA public keys.
	"crypto/ed25519"  // Import the crypto/ed25519 package for Ed25519 public keys.
	"crypto/elliptic" // Import the crypto/elliptic package for EC curves.
	"crypto/rsa"      // Import the crypto/rsa package for RSA public keys.
	"encoding/base64" // Import the encoding/base64 package for decoding JWK parameters.
	"encoding/json"   // Import the encoding/json package for parsing JWKS responses.
	"math/big"        // Import the math/big package for constructing RSA and ECDSA coordinates.
	"sync"            // Import the sync package for thread-safe JWKS caching.
	"time"            // Import the time package for cache TTL and refresh rate limiting.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized JWKS errors.
)

// JWKS cache lifetimes and minimum key size bounds.
const (
	jwksTTL           = 1 * time.Hour    // The cache lifetime for a fetched JSON Web Key Set.
	jwksMinRefreshGap = 30 * time.Second // The minimum interval between forced refreshes on unknown kid.
	minRSAModulusBits = 2048             // The minimum accepted RSA public key modulus size.
)

// jwkDocument represents the top-level JSON Web Key Set payload.
type jwkDocument struct {
	Keys []jwkKey `json:"keys"` // The list of JSON Web Keys advertised by the provider.
}

// jwkKey represents one public key entry from a JSON Web Key Set.
type jwkKey struct {
	Kty string `json:"kty"` // The key type: RSA, EC, or OKP.
	Kid string `json:"kid"` // The key identifier used to match JWT headers.
	Use string `json:"use"` // The intended key use (e.g., sig).
	Alg string `json:"alg"` // The optional algorithm restriction declared by the key.
	N   string `json:"n"`   // The base64url-encoded RSA modulus.
	E   string `json:"e"`   // The base64url-encoded RSA public exponent.
	Crv string `json:"crv"` // The curve name for EC or OKP keys.
	X   string `json:"x"`   // The base64url-encoded X coordinate or OKP public key bytes.
	Y   string `json:"y"`   // The base64url-encoded Y coordinate for EC keys.
}

// jwksKey holds a parsed public key along with optional JWK metadata.
type jwksKey struct {
	pub crypto.PublicKey // The parsed standard library public key (*rsa.PublicKey, *ecdsa.PublicKey, or ed25519.PublicKey).
	alg string           // The optional algorithm constraint declared by the JWK.
}

// jwksCache caches parsed JWK public keys with TTL expiry and rate-limited forced refreshes.
type jwksCache struct {
	timeout     time.Duration      // The per-attempt timeout applied to JWKS HTTP requests.
	mu          sync.RWMutex       // Guards keys, expiresAt, and lastRefresh.
	keys        map[string]jwksKey // The cached keys indexed by kid.
	expiresAt   time.Time          // The instant when the cached JWKS expires.
	lastRefresh time.Time          // The instant of the last forced or scheduled refresh.
}

// newJWKSCache returns an empty JWKS cache using timeout per attempt.
func newJWKSCache(timeout time.Duration) *jwksCache {
	// Default non-positive timeouts so standalone callers still stay bounded.
	if timeout <= 0 {
		// Apply the package default per-attempt timeout.
		timeout = defaultHTTPTimeout
	}
	// Start with an empty cache; the first lookup fetches from the provider.
	return &jwksCache{timeout: timeout}
}

// lookup returns the key identified by kid from jwksURI, fetching the JWKS when
// absent or expired and performing at most one rate-limited forced refresh when
// kid is not present in a fresh cache.
func (c *jwksCache) lookup(ctx context.Context, jwksURI, kid string) (jwksKey, error) {
	// Reject empty key identifiers before touching the cache or network.
	if kid == "" {
		// Require a kid header to match a specific cached key.
		return jwksKey{}, tserr.Empty("kid")
	}
	// Capture the current time once for consistent cache decisions.
	now := discoveryNow()
	// Try a read-locked cache hit first.
	c.mu.RLock()
	// Check whether the cache is still fresh.
	fresh := len(c.keys) > 0 && now.Before(c.expiresAt)
	// Look up the requested key identifier.
	key, ok := c.keys[kid]
	// Release the read lock before returning or refreshing.
	c.mu.RUnlock()
	// Return immediately on a fresh cache hit.
	if fresh && ok {
		// Return the cached public key.
		return key, nil
	}
	// Refresh the cache when expired, or force a rate-limited refresh on unknown kid.
	if err := c.refresh(ctx, jwksURI, !fresh); err != nil {
		// Return the refresh error when the cache cannot be updated.
		return jwksKey{}, err
	}
	// Re-read the cache after refresh.
	c.mu.RLock()
	// Look up the requested key identifier in the refreshed set.
	key, ok = c.keys[kid]
	// Release the read lock before returning.
	c.mu.RUnlock()
	// Fail closed if the key identifier is still unknown.
	if !ok {
		// Report the missing key without echoing untrusted values.
		return jwksKey{}, tserr.NotFound("JWK signing key")
	}
	// Return the matched public key.
	return key, nil
}

// refresh fetches and replaces the cached JWKS if it is expired or if the
// rate-limit window since the previous refresh has elapsed.
func (c *jwksCache) refresh(ctx context.Context, jwksURI string, expired bool) error {
	// Acquire the write lock so concurrent misses coalesce into one fetch.
	c.mu.Lock()
	// Always release the write lock when returning.
	defer c.mu.Unlock()
	// Check the clock under the lock for consistent rate-limiting.
	now := discoveryNow()
	// Skip refreshing if another goroutine already updated the cache.
	if !expired && len(c.keys) > 0 && now.Before(c.expiresAt) && !c.lastRefresh.IsZero() && now.Sub(c.lastRefresh) < jwksMinRefreshGap {
		// Avoid hammering the provider's JWKS endpoint on repeated unknown kids.
		return nil
	}
	// Skip if expired was computed before another goroutine completed a refresh.
	if expired && len(c.keys) > 0 && now.Before(c.expiresAt) {
		// Reuse the freshly populated key set.
		return nil
	}
	// Record the refresh attempt time to rate-limit consecutive forced refreshes.
	c.lastRefresh = now
	// Fetch the bounded JWKS JSON payload.
	body, err := fetchJSON(ctx, jwksURI, "OIDC JWKS", c.timeout)
	// Keep any previously cached keys intact when a refresh fails.
	if err != nil {
		// Return the sanitized fetch error.
		return err
	}
	// Parse all supported signing keys from the JWKS payload.
	keys, err := parseJWKS(body)
	// Do not replace the cache with an invalid or empty key set.
	if err != nil {
		// Return the sanitized parse error.
		return err
	}
	// Replace the cached key map atomically under the lock.
	c.keys = keys
	// Set the expiry relative to the completion time.
	c.expiresAt = discoveryNow().Add(jwksTTL)
	// Indicate that the refresh succeeded.
	return nil
}

// parseJWKS decodes a JWKS JSON document into a map of kid to parsed signing keys.
func parseJWKS(body []byte) (map[string]jwksKey, error) {
	// Decode the top-level keys array.
	var doc jwkDocument
	// Reject malformed JSON payloads without echoing raw content.
	if err := json.Unmarshal(body, &doc); err != nil {
		// Report the invalid JWKS payload.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC JWKS", Detail: "response is not valid JSON"})
	}
	// Store parsed signing keys keyed by kid.
	parsed := make(map[string]jwksKey, len(doc.Keys))
	// Inspect each key entry and skip non-signing or unsupported entries.
	for _, entry := range doc.Keys {
		// Skip keys without an identifier because JWT matching requires kid.
		if entry.Kid == "" {
			// Continue to the next key entry.
			continue
		}
		// Skip keys explicitly marked for a non-signature use such as encryption.
		if entry.Use != "" && entry.Use != "sig" {
			// Continue to the next key entry.
			continue
		}
		// Parse the entry into a standard library public key.
		pub, err := parseJWKPublicKey(entry)
		// Skip unsupported key types or curves so unrelated keys do not break rotation.
		if err != nil {
			// Continue to the next key entry.
			continue
		}
		// Store the parsed signing key indexed by its kid.
		parsed[entry.Kid] = jwksKey{pub: pub, alg: entry.Alg}
	}
	// Require at least one usable signing key in the JWKS.
	if len(parsed) == 0 {
		// Report that no supported signing keys were found.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC JWKS", Detail: "no supported signing keys found"})
	}
	// Return the parsed signing keys.
	return parsed, nil
}

// parseJWKPublicKey converts a single JWK entry into an RSA, ECDSA, or Ed25519 public key.
func parseJWKPublicKey(entry jwkKey) (crypto.PublicKey, error) {
	// Dispatch based on the JWK key type.
	switch entry.Kty {
	case "RSA":
		// Parse an RSA public key from modulus and exponent.
		return parseRSAPublicKey(entry)
	case "EC":
		// Parse an ECDSA public key from curve and coordinates.
		return parseECPublicKey(entry)
	case "OKP":
		// Parse an Ed25519 public key from curve and x bytes.
		return parseOKPPublicKey(entry)
	default:
		// Reject any unsupported key type.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "unsupported key type"})
	}
}

// parseRSAPublicKey decodes an RSA JWK into a validated *rsa.PublicKey.
func parseRSAPublicKey(entry jwkKey) (*rsa.PublicKey, error) {
	// Decode the base64url modulus bytes without padding.
	nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
	// Reject invalid or empty modulus encodings.
	if err != nil || len(nBytes) == 0 {
		// Return a sanitized modulus error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid RSA modulus"})
	}
	// Decode the base64url exponent bytes without padding.
	eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
	// Reject invalid or empty exponent encodings.
	if err != nil || len(eBytes) == 0 {
		// Return a sanitized exponent error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid RSA exponent"})
	}
	// Construct the big-endian modulus integer.
	n := new(big.Int).SetBytes(nBytes)
	// Enforce a minimum RSA key strength.
	if n.BitLen() < minRSAModulusBits {
		// Reject weak RSA moduli.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "RSA modulus is too small"})
	}
	// Construct the big-endian exponent integer.
	eBig := new(big.Int).SetBytes(eBytes)
	// Ensure the exponent fits in a standard Go int and is a valid odd exponent >= 3.
	if !eBig.IsInt64() {
		// Reject excessively large RSA exponents.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid RSA exponent"})
	}
	// Convert the exponent to int64 for range validation.
	eVal := eBig.Int64()
	// Reject even exponents or exponents smaller than 3 or larger than 32-bit max.
	if eVal < 3 || eVal%2 == 0 || eVal > (1<<31-1) {
		// Reject malformed or weak RSA exponents.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid RSA exponent"})
	}
	// Return the validated RSA public key.
	return &rsa.PublicKey{N: n, E: int(eVal)}, nil
}

// parseECPublicKey decodes an EC JWK into a validated *ecdsa.PublicKey.
func parseECPublicKey(entry jwkKey) (*ecdsa.PublicKey, error) {
	// Select the standard library elliptic curve matching the JWK crv field.
	var curve elliptic.Curve
	// Map supported NIST curves only.
	switch entry.Crv {
	case "P-256":
		// Use NIST P-256.
		curve = elliptic.P256()
	case "P-384":
		// Use NIST P-384.
		curve = elliptic.P384()
	case "P-521":
		// Use NIST P-521.
		curve = elliptic.P521()
	default:
		// Reject unsupported elliptic curves.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "unsupported EC curve"})
	}
	// Decode the base64url X coordinate without padding.
	xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
	// Reject invalid or empty X coordinates.
	if err != nil || len(xBytes) == 0 {
		// Return a sanitized coordinate error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid EC x coordinate"})
	}
	// Decode the base64url Y coordinate without padding.
	yBytes, err := base64.RawURLEncoding.DecodeString(entry.Y)
	// Reject invalid or empty Y coordinates.
	if err != nil || len(yBytes) == 0 {
		// Return a sanitized coordinate error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid EC y coordinate"})
	}
	// Construct the big-endian X and Y coordinates.
	x := new(big.Int).SetBytes(xBytes)
	y := new(big.Int).SetBytes(yBytes)
	// Verify that the point lies on the declared curve.
	if !curve.IsOnCurve(x, y) {
		// Reject invalid elliptic curve points.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "EC point is not on curve"})
	}
	// Return the validated ECDSA public key.
	return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
}

// parseOKPPublicKey decodes an OKP/Ed25519 JWK into an ed25519.PublicKey.
func parseOKPPublicKey(entry jwkKey) (ed25519.PublicKey, error) {
	// Accept only the Ed25519 curve for OKP keys.
	if entry.Crv != "Ed25519" {
		// Reject unsupported OKP curves such as X25519.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "unsupported OKP curve"})
	}
	// Decode the raw Ed25519 public key bytes.
	xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
	// Verify the decoded key matches the fixed Ed25519 public key length.
	if err != nil || len(xBytes) != ed25519.PublicKeySize {
		// Reject malformed Ed25519 public key material.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "JWK", Detail: "invalid Ed25519 public key"})
	}
	// Return the validated Ed25519 public key.
	return ed25519.PublicKey(xBytes), nil
}
