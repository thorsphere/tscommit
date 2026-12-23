// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// handler.go implements the OIDC HTTP authentication handlers (login, callback,
// and logout) and session-enforcement middleware using Authorization Code Flow
// with PKCE (S256), confidential client credentials, and stateless cookies.

package oidc

// Import packages
import (
	"context"         // Import the context package for token exchange requests.
	"crypto/sha256"   // Import the crypto/sha256 package for PKCE S256 challenges.
	"crypto/subtle"   // Import the crypto/subtle package for constant-time state comparison.
	"encoding/base64" // Import the encoding/base64 package for encoding random values and PKCE challenges.
	"encoding/json"   // Import the encoding/json package for decoding token responses.
	"io"              // Import the io package for bounded token response reads.
	"net/http"        // Import the net/http package for handlers, requests, and cookies.
	"net/url"         // Import the net/url package for building authorization and token payloads.
	"strings"         // Import the strings package for form bodies and origin normalization.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized configuration errors.
	"github.com/thorsphere/tslog" // Import the tslog package for sanitized warning diagnostics.
)

// OAuth/OIDC parameters and random value byte sizes.
const (
	randomParamBytes = 32       // The entropy size in bytes for state, nonce, and PKCE verifier.
	defaultScope     = "openid" // The minimal OIDC scope requested during login.
)

// tokenResponse holds the subset of the OAuth 2.0 token endpoint response used by this package.
type tokenResponse struct {
	IDToken string `json:"id_token"` // The signed OpenID Connect ID token returned by the provider.
}

// Authenticator coordinates OIDC login, callback, logout, and session validation.
type Authenticator struct {
	cfg            Config          // The validated OIDC client configuration.
	discovery      *discoveryCache // The TTL cache for OpenID Provider metadata.
	jwks           *jwksCache      // The TTL cache for provider signing keys.
	cookies        *cookieCodec    // The codec for encrypted transaction and signed session cookies.
	redirectOrigin string          // The normalized scheme://host origin of the configured redirect URL.
}

// NewAuthenticator validates cfg and returns an Authenticator configured for
// Authorization Code Flow with PKCE (S256).
func NewAuthenticator(cfg Config) (*Authenticator, error) {
	// Validate the issuer URL without exposing raw values in errors.
	if err := validateURL(issuerURLEnv, cfg.IssuerURL); err != nil {
		// Reject invalid issuer URLs.
		return nil, err
	}
	// Validate the redirect URL without exposing raw values in errors.
	if err := validateURL(redirectURLEnv, cfg.RedirectURL); err != nil {
		// Reject invalid redirect URLs.
		return nil, err
	}
	// Require a non-blank client identifier.
	if strings.TrimSpace(cfg.ClientID) == "" {
		// Report the missing client identifier.
		return nil, tserr.Empty(clientIDEnv)
	}
	// Require a non-blank confidential client secret.
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		// Report the missing client secret.
		return nil, tserr.Empty(clientSecretEnv)
	}
	// Default a zero session lifetime to the package default.
	sessionTTL := cfg.SessionTTL
	if sessionTTL == 0 {
		// Use the default eight-hour session lifetime.
		sessionTTL = defaultSessionTTL
	}
	// Default a zero HTTP timeout to the package default and reject negative durations.
	httpTimeout := cfg.HTTPTimeout
	if httpTimeout == 0 {
		// Use the default 15-second per-attempt timeout.
		httpTimeout = defaultHTTPTimeout
	}
	if httpTimeout < 0 {
		// Report the invalid timeout without exposing internal values.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: httpTimeoutEnv, Detail: "must be positive"})
	}
	// Parse the validated redirect URL to derive cookie security and same-origin checks.
	redirectURL, err := url.Parse(cfg.RedirectURL)
	// Fail closed if parsing unexpectedly fails.
	if err != nil {
		// Return a sanitized URL error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: redirectURLEnv, Detail: "could not parse URL"})
	}
	// Normalize scheme and host for exact Origin comparisons.
	scheme := strings.ToLower(redirectURL.Scheme)
	// Enable Secure and __Host- cookie prefixes on HTTPS deployments.
	secure := scheme == "https"
	// Initialize the stateless cookie codec.
	cookies, err := newCookieCodec(cfg.SessionSecret, secure, sessionTTL)
	// Propagate secret length or TTL errors.
	if err != nil {
		// Return the sanitized cookie codec error.
		return nil, err
	}
	// Store the normalized durations back on the copy.
	cfg.SessionTTL = sessionTTL
	cfg.HTTPTimeout = httpTimeout
	// Return the ready-to-use Authenticator.
	return &Authenticator{
		cfg:            cfg,
		discovery:      newDiscoveryCache(cfg.IssuerURL, httpTimeout),
		jwks:           newJWKSCache(httpTimeout),
		cookies:        cookies,
		redirectOrigin: scheme + "://" + strings.ToLower(redirectURL.Host),
	}, nil
}

// HandleLogin starts an OIDC Authorization Code Flow with PKCE (S256), storing
// the state, nonce, and verifier in an encrypted cookie and redirecting to the provider.
func (a *Authenticator) HandleLogin(w http.ResponseWriter, r *http.Request) {
	// Apply defensive cache and content headers to the login redirect.
	setAuthHeaders(w)
	// Resolve provider endpoints from discovery metadata.
	doc, err := a.discovery.get(r.Context())
	// Fail closed if provider discovery is unavailable or invalid.
	if err != nil {
		// Log the sanitized discovery failure without exposing URLs or secrets.
		tslog.Warn("OIDC discovery failed during login: " + err.Error())
		// Return a generic bad gateway response.
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		// Stop before setting cookies or redirecting.
		return
	}
	// Generate cryptographically random state for CSRF protection.
	state, err := randomBase64URL(randomParamBytes)
	if err != nil {
		// Fail closed if the random source is unavailable.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		// Stop before redirecting.
		return
	}
	// Generate cryptographically random nonce for ID token replay protection.
	nonce, err := randomBase64URL(randomParamBytes)
	if err != nil {
		// Fail closed if the random source is unavailable.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		// Stop before redirecting.
		return
	}
	// Generate cryptographically random PKCE code verifier.
	verifier, err := randomBase64URL(randomParamBytes)
	if err != nil {
		// Fail closed if the random source is unavailable.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		// Stop before redirecting.
		return
	}
	// Encrypt and seal the transaction parameters into the short-lived cookie.
	txCookie, err := a.cookies.encodeTxCookie(txPayload{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
	})
	if err != nil {
		// Fail closed if the transaction cookie cannot be created.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		// Stop before redirecting.
		return
	}
	// Parse the validated authorization endpoint to append query parameters safely.
	authURL, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		// Fail closed if the authorization endpoint cannot be parsed.
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		// Stop before redirecting.
		return
	}
	// Compute the S256 PKCE code challenge from the verifier.
	challengeSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])
	// Populate the standard OIDC authorization request query parameters.
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", a.cfg.ClientID)
	q.Set("redirect_uri", a.cfg.RedirectURL)
	q.Set("scope", defaultScope)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()
	// Store the encrypted transaction cookie on the response.
	http.SetCookie(w, txCookie)
	// Redirect the browser to Pocket ID's authorization endpoint.
	http.Redirect(w, r, authURL.String(), http.StatusFound)
}

// HandleCallback completes the OIDC login by clearing the transaction cookie,
// validating state, exchanging the authorization code with PKCE and client
// credentials, verifying the ID token, and minting a signed session cookie.
func (a *Authenticator) HandleCallback(w http.ResponseWriter, r *http.Request) {
	// Apply defensive cache and content headers to the callback response.
	setAuthHeaders(w)
	// Always clear the login transaction cookie immediately so it cannot be replayed.
	http.SetCookie(w, a.cookies.clearTxCookie())
	// Read query parameters from the callback request.
	q := r.URL.Query()
	// Reject provider-returned authentication errors without echoing untrusted descriptions.
	if q.Get("error") != "" {
		// Log a sanitized warning without untrusted query parameters.
		tslog.Warn("OIDC provider rejected authentication callback")
		// Return a generic unauthorized response.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before inspecting cookies or calling the token endpoint.
		return
	}
	// Decrypt and validate the in-flight transaction cookie.
	tx, err := a.cookies.decodeTxCookie(r)
	if err != nil {
		// Reject missing, tampered, or expired login transactions.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before calling the token endpoint.
		return
	}
	// Require non-empty authorization code and state parameters.
	code := q.Get("code")
	state := q.Get("state")
	if code == "" || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(tx.State)) != 1 {
		// Reject missing parameters or mismatched CSRF state in constant time.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before calling the token endpoint.
		return
	}
	// Resolve provider metadata for the token endpoint and JWKS URI.
	doc, err := a.discovery.get(r.Context())
	if err != nil {
		// Log the sanitized discovery failure without exposing URLs or secrets.
		tslog.Warn("OIDC discovery failed during callback: " + err.Error())
		// Return a generic bad gateway response.
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		// Stop before exchanging the code.
		return
	}
	// Exchange the authorization code for an ID token using confidential client credentials and PKCE.
	idToken, err := a.exchangeCode(r.Context(), doc.TokenEndpoint, code, tx.CodeVerifier)
	if err != nil {
		// Log a sanitized warning without exposing codes or secrets.
		tslog.Warn("OIDC token exchange failed")
		// Return a generic bad gateway response.
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		// Stop before minting a session.
		return
	}
	// Parse the JWT header to identify the signing key ID.
	hdr, _, _, _, err := parseJWTHeader(idToken)
	if err != nil {
		// Reject malformed or unsecured ID tokens.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before minting a session.
		return
	}
	// Look up the signing key (performs a rate-limited JWKS refresh on unknown kid).
	key, err := a.jwks.lookup(r.Context(), doc.JWKSURI, hdr.Kid)
	if err != nil {
		// Log a sanitized warning without exposing token contents.
		tslog.Warn("OIDC signing key lookup failed")
		// Return a generic unauthorized response.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before minting a session.
		return
	}
	// Verify the ID token signature and all required OpenID Connect claims.
	sub, err := verifyIDToken(idToken, key, a.cfg.IssuerURL, a.cfg.ClientID, tx.Nonce, now())
	if err != nil {
		// Log a sanitized warning without exposing token contents.
		tslog.Warn("OIDC ID token verification failed")
		// Return a generic unauthorized response.
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		// Stop before minting a session.
		return
	}
	// Mint the minimal signed session cookie containing only sub and exp.
	sessionCookie, err := a.cookies.encodeSessionCookie(sub)
	if err != nil {
		// Fail closed if the session cookie cannot be minted.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		// Stop before redirecting.
		return
	}
	// Attach the signed session cookie to the response.
	http.SetCookie(w, sessionCookie)
	// Redirect the authenticated browser back to the application root.
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// HandleLogout verifies same-origin request headers for CSRF protection, clears
// the session cookie, and responds with 204 No Content.
func (a *Authenticator) HandleLogout(w http.ResponseWriter, r *http.Request) {
	// Apply defensive cache and content headers to the logout response.
	setAuthHeaders(w)
	// Require same-origin browser metadata before clearing the session.
	if !a.isSameOrigin(r) {
		// Reject potential cross-site logout requests.
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		// Stop without clearing the session cookie.
		return
	}
	// Expire the session cookie in the browser.
	http.SetCookie(w, a.cookies.clearSessionCookie())
	// Confirm logout with no response body.
	w.WriteHeader(http.StatusNoContent)
}

// RequireSession wraps next so requests must carry a valid session cookie.
// Requests without a valid session invoke onUnauthenticated, or receive 401
// Unauthorized if onUnauthenticated is nil.
func (a *Authenticator) RequireSession(next http.Handler, onUnauthenticated http.HandlerFunc) http.Handler {
	// Return middleware enforcing the signed session cookie.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Validate the signed session cookie and its expiration.
		if _, err := a.cookies.decodeSessionCookie(r); err != nil {
			// Invoke the caller-provided fallback when configured.
			if onUnauthenticated != nil {
				// Let callers redirect page routes or return 401 for API routes.
				onUnauthenticated(w, r)
				// Stop before invoking the protected handler.
				return
			}
			// Default to a generic 401 Unauthorized response.
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			// Stop before invoking the protected handler.
			return
		}
		// Forward the authenticated request to the protected handler.
		next.ServeHTTP(w, r)
	})
}

// exchangeCode exchanges an authorization code and PKCE verifier at tokenEndpoint
// using confidential client credentials and returns the raw id_token string.
func (a *Authenticator) exchangeCode(ctx context.Context, tokenEndpoint, code, codeVerifier string) (string, error) {
	// Build the standard OAuth 2.0 authorization code exchange form payload.
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", a.cfg.RedirectURL)
	form.Set("client_id", a.cfg.ClientID)
	form.Set("client_secret", a.cfg.ClientSecret)
	form.Set("code_verifier", codeVerifier)
	// Apply the per-attempt timeout while preserving any shorter caller deadline.
	attemptCtx, cancel := context.WithTimeout(ctx, a.cfg.HTTPTimeout)
	// Always release the per-attempt timer resources.
	defer cancel()
	// Construct the POST request bound to attemptCtx.
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		// Return a sanitized request construction error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "token_endpoint", Detail: "could not construct request"})
	}
	// Declare the form-encoded body and JSON response expectation.
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	// Execute the outbound request through the package seam.
	resp, err := sendRequest(req)
	if err != nil {
		// Return a sanitized transport error without leaking credentials.
		return "", tserr.NotAvailable(&tserr.NotAvailableArgs{S: "OIDC token endpoint"})
	}
	// Always close the response body before returning.
	defer resp.Body.Close()
	// Reject redirects and non-OK status codes.
	if resp.StatusCode != http.StatusOK {
		// Report the status mismatch without echoing response content.
		return "", tserr.StatusNotMatching(&tserr.StatusNotMatchingArgs{Expected: http.StatusOK, Actual: resp.StatusCode})
	}
	// Read a bounded response body to prevent memory exhaustion.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		// Return a sanitized read failure.
		return "", tserr.NotAvailable(&tserr.NotAvailableArgs{S: "OIDC token endpoint"})
	}
	// Reject oversized token responses.
	if len(body) > maxResponseBytes {
		// Return a sanitized size-limit error.
		return "", tserr.TooLarge(&tserr.TooLargeArgs{F: "OIDC token response", Actual: int64(len(body)), MaxBytes: maxResponseBytes})
	}
	// Decode the token endpoint JSON payload.
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		// Reject malformed token responses.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC token response", Detail: "response is not valid JSON"})
	}
	// Require a non-empty ID token in the response.
	if tok.IDToken == "" {
		// Reject responses lacking an id_token.
		return "", tserr.Empty("id_token")
	}
	// Return the raw ID token string for verification.
	return tok.IDToken, nil
}

// isSameOrigin reports whether r includes same-origin Sec-Fetch-Site or Origin metadata
// matching the configured redirect URL origin.
func (a *Authenticator) isSameOrigin(r *http.Request) bool {
	// Read browser CSRF protection headers.
	fetchSite := r.Header.Get("Sec-Fetch-Site")
	origin := r.Header.Get("Origin")
	// Require at least one same-origin signal to fail closed against CSRF.
	if fetchSite == "" && origin == "" {
		// Reject requests without Origin or Sec-Fetch-Site headers.
		return false
	}
	// Reject requests marked as cross-site or same-site by Fetch Metadata.
	if fetchSite != "" && fetchSite != "same-origin" {
		// Reject non-same-origin requests.
		return false
	}
	// Reject requests whose Origin header does not match the configured origin.
	// Allow Origin: null only when Fetch Metadata confirms the request is same-origin,
	// as Firefox sends Origin: null under Referrer-Policy: no-referrer.
	if origin != "" && strings.ToLower(origin) != a.redirectOrigin && !(fetchSite == "same-origin" && strings.EqualFold(origin, "null")) {
		// Reject mismatched origins.
		return false
	}
	// Allow the verified same-origin request.
	return true
}

// setAuthHeaders applies standard cache and hardening headers to auth endpoint responses.
func setAuthHeaders(w http.ResponseWriter) {
	// Prevent caching of redirects, cookies, and authentication failures.
	w.Header().Set("Cache-Control", "no-store")
	// Prevent MIME type sniffing.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Suppress Referer leakage from authentication responses.
	w.Header().Set("Referrer-Policy", "no-referrer")
}

// randomBase64URL returns n cryptographically random bytes encoded as unpadded base64url.
func randomBase64URL(n int) (string, error) {
	// Allocate the requested entropy buffer.
	buf := make([]byte, n)
	// Fill the buffer via the package randomness seam.
	if _, err := randRead(buf); err != nil {
		// Return a sanitized RNG failure.
		return "", tserr.NotAvailable(&tserr.NotAvailableArgs{S: "random source"})
	}
	// Encode without padding for URL and cookie safety.
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
