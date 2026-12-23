// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// discovery.go provides the outbound HTTP client seam, bounded JSON fetching,
// and TTL-cached OpenID Provider discovery metadata retrieval and validation
// (exact issuer match and endpoint URL transport checks).

package oidc

// Import packages
import (
	"context"       // Import the context package for request cancellation and deadlines.
	"encoding/json" // Import the encoding/json package for decoding discovery metadata.
	"io"            // Import the io package for bounded response reads.
	"net/http"      // Import the net/http package for outbound OIDC requests.
	"strings"       // Import the strings package for constructing the discovery URL.
	"sync"          // Import the sync package for thread-safe discovery caching.
	"time"          // Import the time package for HTTP timeouts and cache TTLs.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized OIDC errors.
)

// Outbound HTTP budgets, discovery path, and cache lifetimes.
const (
	discoverySuffix  = "/.well-known/openid-configuration" // The standard OpenID Provider metadata path.
	oidcHTTPTimeout  = 10 * time.Second                    // The timeout applied to outbound OIDC HTTP calls.
	maxResponseBytes = 1 << 20                             // The maximum bytes read from any discovery or JWKS response.
	discoveryTTL     = 1 * time.Hour                       // The cache lifetime for validated discovery metadata.
)

// oidcClient performs outbound OIDC requests with bounded timeouts and redirects disabled.
var oidcClient = &http.Client{
	Timeout: oidcHTTPTimeout,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		// Never follow redirects when fetching provider metadata, keys, or tokens.
		return http.ErrUseLastResponse
	},
}

// sendRequest executes an outbound OIDC HTTP request. Tests replace it to avoid remote calls.
var sendRequest = oidcClient.Do

// discoveryNow returns the current time for cache expiry checks. Tests replace it for deterministic timing.
var discoveryNow = time.Now

// discoveryDocument holds the validated subset of OpenID Provider metadata required by this package.
type discoveryDocument struct {
	Issuer                string `json:"issuer"`                 // The exact issuer identifier advertised by the provider.
	AuthorizationEndpoint string `json:"authorization_endpoint"` // The URL where users authenticate.
	TokenEndpoint         string `json:"token_endpoint"`         // The URL where authorization codes are exchanged.
	JWKSURI               string `json:"jwks_uri"`               // The URL serving the provider's JSON Web Key Set.
}

// discoveryCache caches validated OpenID Provider metadata with a bounded TTL.
type discoveryCache struct {
	issuerURL string            // The configured issuer URL used for discovery and exact-match validation.
	mu        sync.RWMutex      // Guards doc and expiresAt.
	doc       discoveryDocument // The most recently validated discovery metadata.
	expiresAt time.Time         // The instant when the cached metadata must be refetched.
}

// newDiscoveryCache returns a cache bound to issuerURL.
func newDiscoveryCache(issuerURL string) *discoveryCache {
	// Store the configured issuer identifier without mutating trailing slashes.
	return &discoveryCache{issuerURL: issuerURL}
}

// get returns validated discovery metadata, fetching it when absent or expired.
func (c *discoveryCache) get(ctx context.Context) (discoveryDocument, error) {
	// Capture the current time once for consistent cache checks.
	now := discoveryNow()
	// Check the cache under a read lock first.
	c.mu.RLock()
	// Reuse cached metadata when it has not expired.
	if c.doc.Issuer != "" && now.Before(c.expiresAt) {
		// Copy the cached document before releasing the lock.
		doc := c.doc
		// Release the read lock before returning.
		c.mu.RUnlock()
		// Return the cached discovery metadata.
		return doc, nil
	}
	// Release the read lock before acquiring the write lock.
	c.mu.RUnlock()
	// Acquire the write lock to avoid thundering-herd fetches.
	c.mu.Lock()
	// Always release the write lock when returning.
	defer c.mu.Unlock()
	// Re-check the cache in case another goroutine refreshed it while waiting.
	now = discoveryNow()
	// Return the freshly cached document if still valid.
	if c.doc.Issuer != "" && now.Before(c.expiresAt) {
		// Return the cached discovery metadata.
		return c.doc, nil
	}
	// Fetch and validate the discovery document from the provider.
	doc, err := fetchDiscovery(ctx, c.issuerURL)
	// Leave any expired cache untouched on failure.
	if err != nil {
		// Return the sanitized fetch or validation error.
		return discoveryDocument{}, err
	}
	// Cache the validated metadata for the configured TTL.
	c.doc = doc
	// Set the expiry relative to the completion time.
	c.expiresAt = discoveryNow().Add(discoveryTTL)
	// Return the newly fetched discovery metadata.
	return doc, nil
}

// fetchDiscovery retrieves and validates the OpenID Provider metadata document for issuerURL.
func fetchDiscovery(ctx context.Context, issuerURL string) (discoveryDocument, error) {
	// Build the well-known discovery endpoint without introducing a double slash.
	metadataURL := strings.TrimRight(issuerURL, "/") + discoverySuffix
	// Read the bounded response body from the discovery endpoint.
	body, err := fetchJSON(ctx, metadataURL, "OIDC discovery")
	// Fail closed when the provider metadata cannot be fetched.
	if err != nil {
		// Return the sanitized transport error.
		return discoveryDocument{}, err
	}
	// Decode only the required metadata fields.
	var doc discoveryDocument
	// Reject malformed JSON without echoing the response body.
	if err := json.Unmarshal(body, &doc); err != nil {
		// Report the invalid metadata document.
		return discoveryDocument{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC discovery", Detail: "response is not valid JSON"})
	}
	// Require an exact match between the configured issuer and advertised issuer.
	if doc.Issuer != issuerURL {
		// Reject mismatched issuer identifiers without echoing either URL.
		return discoveryDocument{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC discovery", Detail: "issuer does not match configured OIDC_ISSUER_URL"})
	}
	// Validate the authorization endpoint URL against the package transport rules.
	if err := validateURL("authorization_endpoint", doc.AuthorizationEndpoint); err != nil {
		// Return the sanitized URL validation error.
		return discoveryDocument{}, err
	}
	// Validate the token endpoint URL against the package transport rules.
	if err := validateURL("token_endpoint", doc.TokenEndpoint); err != nil {
		// Return the sanitized URL validation error.
		return discoveryDocument{}, err
	}
	// Validate the JWKS URI against the package transport rules.
	if err := validateURL("jwks_uri", doc.JWKSURI); err != nil {
		// Return the sanitized URL validation error.
		return discoveryDocument{}, err
	}
	// Return the validated discovery metadata.
	return doc, nil
}

// fetchJSON performs a GET request to rawURL and returns the bounded response body,
// rejecting non-200 responses and oversized payloads without echoing rawURL or body content.
func fetchJSON(ctx context.Context, rawURL, label string) ([]byte, error) {
	// Reject a nil context before building the request.
	if ctx == nil {
		// Report the missing context to the caller.
		return nil, tserr.Empty("context")
	}
	// Construct a GET request bound to ctx.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	// Return a sanitized error if the request cannot be built.
	if err != nil {
		// Avoid exposing the target URL in the error message.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: label, Detail: "could not construct request"})
	}
	// Request JSON explicitly from the provider.
	req.Header.Set("Accept", "application/json")
	// Execute the outbound request through the package seam.
	resp, err := sendRequest(req)
	// Fail closed on network, timeout, or redirect errors without leaking URL details.
	if err != nil {
		// Return a sanitized request failure.
		return nil, tserr.NotAvailable(&tserr.NotAvailableArgs{S: label})
	}
	// Always close the response body before returning.
	defer resp.Body.Close()
	// Reject redirects and any non-OK status codes.
	if resp.StatusCode != http.StatusOK {
		// Report the unexpected status without echoing response content.
		return nil, tserr.StatusNotMatching(&tserr.StatusNotMatchingArgs{Expected: http.StatusOK, Actual: resp.StatusCode})
	}
	// Read at most maxResponseBytes+1 so oversized responses can be detected cleanly.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	// Fail on body read errors without exposing partial content.
	if err != nil {
		// Return a sanitized read failure.
		return nil, tserr.NotAvailable(&tserr.NotAvailableArgs{S: label})
	}
	// Reject responses that exceed the maximum allowed size.
	if len(body) > maxResponseBytes {
		// Report the size violation cleanly.
		return nil, tserr.TooLarge(&tserr.TooLargeArgs{F: label, Actual: int64(len(body)), MaxBytes: maxResponseBytes})
	}
	// Return the bounded JSON payload.
	return body, nil
}
