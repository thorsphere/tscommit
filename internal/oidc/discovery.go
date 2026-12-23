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
	"errors"        // Import the errors package for identifying non-retryable redirect errors.
	"io"            // Import the io package for bounded response reads.
	"net/http"      // Import the net/http package for outbound OIDC requests.
	"strings"       // Import the strings package for constructing the discovery URL.
	"sync"          // Import the sync package for thread-safe discovery caching.
	"time"          // Import the time package for HTTP timeouts and cache TTLs.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized OIDC errors.
)

// Outbound HTTP budgets, discovery path, retry backoff bounds, and cache lifetimes.
const (
	discoverySuffix  = "/.well-known/openid-configuration" // The standard OpenID Provider metadata path.
	fetchRetryBase   = 1 * time.Second                     // The initial delay between transient fetch retries.
	fetchRetryMax    = 5 * time.Second                     // The maximum delay between transient fetch retries.
	maxFetchAttempts = 20                                  // The safety ceiling on attempts within a single retry budget.
	minAttemptTime   = 250 * time.Millisecond              // The minimum remaining budget required to start another attempt.
	maxResponseBytes = 1 << 20                             // The maximum bytes read from any discovery or JWKS response.
	discoveryTTL     = 1 * time.Hour                       // The cache lifetime for validated discovery metadata.
)

// oidcClient performs outbound OIDC requests with redirects disabled.
// Per-attempt timeouts are applied via request context so they are configurable per Authenticator.
var oidcClient = &http.Client{
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		// Never follow redirects when fetching provider metadata, keys, or tokens.
		return http.ErrUseLastResponse
	},
}

// sendRequest executes an outbound OIDC HTTP request. Tests replace it to avoid remote calls.
var sendRequest = oidcClient.Do

// discoveryNow returns the current time for cache expiry checks. Tests replace it for deterministic timing.
var discoveryNow = time.Now

// retryWait pauses between transient fetch retries until delay elapses or ctx is done. Tests replace it to avoid sleeping.
var retryWait = waitForRetry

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
	timeout   time.Duration     // The per-attempt timeout applied to discovery HTTP requests.
	mu        sync.RWMutex      // Guards doc and expiresAt.
	doc       discoveryDocument // The most recently validated discovery metadata.
	expiresAt time.Time         // The instant when the cached metadata must be refetched.
}

// newDiscoveryCache returns a cache bound to issuerURL using timeout per attempt.
func newDiscoveryCache(issuerURL string, timeout time.Duration) *discoveryCache {
	// Default non-positive timeouts so standalone callers still stay bounded.
	if timeout <= 0 {
		// Apply the package default per-attempt timeout.
		timeout = defaultHTTPTimeout
	}
	// Store the configured issuer identifier without mutating trailing slashes.
	return &discoveryCache{issuerURL: issuerURL, timeout: timeout}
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
	doc, err := fetchDiscovery(ctx, c.issuerURL, c.timeout)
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
func fetchDiscovery(ctx context.Context, issuerURL string, timeout time.Duration) (discoveryDocument, error) {
	// Build the well-known discovery endpoint without introducing a double slash.
	metadataURL := strings.TrimRight(issuerURL, "/") + discoverySuffix
	// Read the bounded response body from the discovery endpoint.
	body, err := fetchJSON(ctx, metadataURL, "OIDC discovery", timeout)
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
// retrying transient transport and 5xx failures with exponential backoff until timeout
// is exhausted, and rejecting non-200 responses and oversized payloads without echoing rawURL or body content.
func fetchJSON(ctx context.Context, rawURL, label string, timeout time.Duration) ([]byte, error) {
	// Reject a nil context before building the request.
	if ctx == nil {
		// Report the missing context to the caller.
		return nil, tserr.Empty("context")
	}
	// Apply the single total budget across all attempts and retry waits.
	budgetCtx, cancel := context.WithTimeout(ctx, timeout)
	// Always release the budget timer resources.
	defer cancel()
	// Derive a per-attempt cap so a single hanging socket cannot consume the whole budget.
	perAttempt := max(timeout/2, time.Second)
	// Track the most recent sanitized failure across attempts.
	var lastErr error
	// Track simulated elapsed wait time so retries remain bounded even when retryWait is stubbed.
	var spent time.Duration
	// Retry transient failures within the total budget using capped exponential backoff.
	for attempt := 1; attempt <= maxFetchAttempts; attempt++ {
		// Stop before issuing another request if the caller or budget context has ended.
		if budgetCtx.Err() != nil && lastErr != nil {
			// Preserve the last sanitized upstream failure.
			return nil, lastErr
		}
		// Compute the remaining budget for this attempt.
		remaining := timeout - spent
		// Leave room for the upstream call when a prior attempt already ran.
		if attempt > 1 && remaining < minAttemptTime {
			// Exit with the last sanitized failure rather than issuing a doomed call.
			return nil, lastErr
		}
		// Cap each attempt by both perAttempt and the remaining budget.
		attemptTimeout := perAttempt
		if deadline, ok := budgetCtx.Deadline(); ok {
			// Honor whichever remaining time is tighter.
			if dlRemaining := time.Until(deadline); dlRemaining < attemptTimeout {
				// Avoid exceeding the budget context deadline.
				attemptTimeout = dlRemaining
			}
		}
		// Fetch the body once and report whether a failure is transient.
		body, retryable, err := fetchJSONOnce(budgetCtx, rawURL, label, attemptTimeout)
		// Return immediately on success or non-retryable failure.
		if err == nil || !retryable {
			// Preserve the body or sanitized error verbatim.
			return body, err
		}
		// Keep the latest sanitized failure in case the budget runs out.
		lastErr = err
		// Skip waiting after the final allowed attempt.
		if attempt == maxFetchAttempts {
			// Exit the retry loop and return lastErr.
			break
		}
		// Compute the next exponential backoff delay capped at fetchRetryMax.
		delay := retryDelay(attempt)
		// Stop retrying if waiting would leave no usable budget for another attempt.
		if spent+delay+minAttemptTime > timeout {
			// Return the last sanitized failure instead of sleeping past the budget.
			return nil, lastErr
		}
		// Wait until delay elapses or the budget/caller context is canceled.
		if waitErr := retryWait(budgetCtx, delay); waitErr != nil {
			// Return the last sanitized fetch failure when canceled during backoff.
			return nil, lastErr
		}
		// Account for the completed backoff wait against the total budget.
		spent += delay
	}
	// Return the final sanitized transient failure after exhausting the budget.
	return nil, lastErr
}

// retryDelay returns the capped exponential backoff delay after the given 1-based attempt.
func retryDelay(attempt int) time.Duration {
	// Start from the base retry delay.
	delay := fetchRetryBase
	// Double the delay for each subsequent retry while clamping at fetchRetryMax.
	for i := 1; i < attempt && delay < fetchRetryMax; i++ {
		// Advance to the next backoff step.
		delay *= 2
	}
	// Clamp the final delay so cold-start polling stays responsive.
	if delay > fetchRetryMax {
		// Return the maximum allowed backoff interval.
		return fetchRetryMax
	}
	// Return the computed backoff interval.
	return delay
}

// fetchJSONOnce performs one bounded GET request to rawURL with timeout and reports whether
// any returned error is transient and safe to retry.
func fetchJSONOnce(ctx context.Context, rawURL, label string, timeout time.Duration) ([]byte, bool, error) {
	// Apply the per-attempt timeout while preserving any shorter caller deadline.
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	// Always release the per-attempt timer resources.
	defer cancel()
	// Construct a GET request bound to attemptCtx.
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
	// Return a sanitized error if the request cannot be built.
	if err != nil {
		// Avoid exposing the target URL in the error message.
		return nil, false, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: label, Detail: "could not construct request"})
	}
	// Request JSON explicitly from the provider.
	req.Header.Set("Accept", "application/json")
	// Execute the outbound request through the package seam.
	resp, err := sendRequest(req)
	// Fail closed on network, timeout, or redirect errors without leaking URL details.
	if err != nil {
		// Do not retry refused redirects or canceled caller contexts.
		retryable := !errors.Is(err, http.ErrUseLastResponse) && ctx.Err() == nil
		// Return a sanitized request failure alongside retryability.
		return nil, retryable, tserr.NotAvailable(&tserr.NotAvailableArgs{S: label})
	}
	// Always close the response body before returning.
	defer resp.Body.Close()
	// Reject redirects and any non-OK status codes.
	if resp.StatusCode != http.StatusOK {
		// Report the unexpected status without echoing response content.
		return nil, isTransientStatus(resp.StatusCode), tserr.StatusNotMatching(&tserr.StatusNotMatchingArgs{Expected: http.StatusOK, Actual: resp.StatusCode})
	}
	// Read at most maxResponseBytes+1 so oversized responses can be detected cleanly.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	// Fail on body read errors without exposing partial content.
	if err != nil {
		// Return a sanitized read failure.
		return nil, ctx.Err() == nil, tserr.NotAvailable(&tserr.NotAvailableArgs{S: label})
	}
	// Reject responses that exceed the maximum allowed size.
	if len(body) > maxResponseBytes {
		// Report the size violation cleanly without retrying.
		return nil, false, tserr.TooLarge(&tserr.TooLargeArgs{F: label, Actual: int64(len(body)), MaxBytes: maxResponseBytes})
	}
	// Return the bounded JSON payload.
	return body, false, nil
}

// isTransientStatus reports whether status indicates a temporary upstream failure worth retrying.
func isTransientStatus(status int) bool {
	// Retry only transient server-side errors commonly seen during cold starts or restarts.
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		// Indicate that a subsequent attempt may succeed.
		return true
	default:
		// Avoid retrying client errors, redirects, or unexpected statuses.
		return false
	}
}

// waitForRetry blocks until delay elapses or ctx is canceled.
func waitForRetry(ctx context.Context, delay time.Duration) error {
	// Allocate a single timer so it can be stopped cleanly on cancellation.
	timer := time.NewTimer(delay)
	// Ensure the timer does not leak if ctx finishes first.
	defer timer.Stop()
	// Wait for either the retry delay or caller cancellation.
	select {
	case <-ctx.Done():
		// Stop waiting when the request context ends.
		return ctx.Err()
	case <-timer.C:
		// Proceed with the next retry attempt.
		return nil
	}
}
