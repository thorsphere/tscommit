// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web

// Import packages
import (
	"context"  // Import the context package for graceful shutdown.
	"net/http" // Import the net/http package for handler routing.
	"net/url"  // Import the net/url package for validating the upstream origin.
	"strconv"  // Import the strconv package for validating explicit port numbers.
	"strings"  // Import the strings package for checking the configured origin.
	"time"     // Import the time package for timeout margins.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for Cloud Run and health handling.
	"github.com/thorsphere/tscommit"              // Import the tscommit package for the generation time budget.
	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the upstream generation path.
	"github.com/thorsphere/tserr"                 // Import the tserr package for configuration errors.
	"github.com/thorsphere/tsoidc"                // Import the tsoidc package for authentication handlers and middleware.
)

// Frontend health route, auth routes, environment variables, and request budgets.
const (
	healthPath     = "/web/healthz"                                // The frontend liveness endpoint on Cloud Run.
	loginPath      = "/auth/login"                                 // The OIDC login initiation endpoint.
	callbackPath   = "/id/callback"                                // The OIDC authorization callback endpoint.
	logoutPath     = "/auth/logout"                                // The session logout endpoint.
	serviceURLEnv  = "TSCOMMIT_SERVICE_URL"                        // The environment variable for the API origin.
	apiTokenEnv    = "API_TOKEN"                                   // The environment variable for the server-side API bearer token.
	upstreamTime   = tscommit.MaxGenerateDuration + 30*time.Second // The outbound deadline, above the API request budget.
	requestTimeout = upstreamTime + 10*time.Second                 // The frontend budget, including forwarding overhead.
)

// runServer runs the HTTP service until shutdown. Tests replace it to avoid listening on a socket.
var runServer = lpsrv.RunContext

// parseUpstreamEndpoint validates origin as a bare API origin (with at most a
// trailing slash) and returns the full upstream generation endpoint URL, or an
// error without echoing the supplied URL.
func parseUpstreamEndpoint(origin string) (string, error) {
	// Parse the configured origin without exposing possibly sensitive parse errors.
	u, err := url.Parse(origin)
	// Require a bare origin with at most a trailing slash and no opaque, credential, query, or fragment components.
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		// Report the contract without repeating the supplied URL.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: serviceURLEnv, Detail: "must be a bare API origin without credentials, path, query, or fragment"})
	}
	// Reject an empty or out-of-range explicit port at startup.
	if port := u.Port(); port != "" {
		// Parse the port number in base 10.
		n, err := strconv.Atoi(port)
		// Require a valid TCP port in [1, 65535].
		if err != nil || n < 1 || n > 65535 {
			// Report the invalid port without echoing origin.
			return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: serviceURLEnv, Detail: "must use a valid TCP port between 1 and 65535"})
		}
	}
	// Normalize scheme and hostname case before checking transport rules.
	scheme := strings.ToLower(u.Scheme)
	// Normalize hostname case for loopback comparison.
	host := strings.ToLower(u.Hostname())
	// Allow cleartext only for explicit loopback addresses used in local development.
	if scheme != "https" && !(scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")) {
		// Reject sending the bearer token and diff over remote cleartext HTTP.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: serviceURLEnv, Detail: "must use HTTPS except for local loopback development"})
	}
	// Store the normalized scheme so the constructed endpoint is canonical.
	u.Scheme = scheme
	// Replace the optional trailing slash with the shared upstream route.
	u.Path = api.GeneratePath
	// Return the validated generation endpoint URL.
	return u.String(), nil
}

// redirectToLogin responds with a non-cacheable redirect to the OIDC login route.
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	// Prevent caching of auth redirects.
	w.Header().Set("Cache-Control", "no-store")
	// Redirect unauthenticated page and asset requests to start login.
	http.Redirect(w, r, loginPath, http.StatusFound)
}

// NewHandler returns the frontend routes for origin secured by auth and
// backed by apiToken, or an error if any configuration argument is invalid or
// the embedded page cannot be rendered.
func NewHandler(origin, apiToken string, auth *tsoidc.Authenticator) (http.Handler, error) {
	// Validate the upstream origin and build the target generation endpoint.
	endpoint, err := parseUpstreamEndpoint(origin)
	// Fail construction when the origin violates the transport or URL contract.
	if err != nil {
		// Return the sanitized validation error.
		return nil, err
	}
	// Validate the server-side API bearer token before exposing any route.
	if err := lpsrv.ValidateBearerToken(apiToken); err != nil {
		// Return the token validation error without echoing the token.
		return nil, err
	}
	// Require an initialized OIDC authenticator so routes always fail closed.
	if auth == nil {
		// Report the missing authenticator dependency.
		return nil, tserr.Empty("OIDC authenticator")
	}
	// Allocate a router isolated from the API server.
	mux := http.NewServeMux()
	// Install the embedded page and assets behind the session middleware.
	if err := registerWebRoutes(mux, auth); err != nil {
		// Do not serve a partial frontend.
		return nil, err
	}
	// Register a local liveness probe that does not require authentication or call the API.
	mux.Handle(healthPath, lpsrv.HealthHandler())
	// Register the OIDC authentication lifecycle endpoints.
	mux.HandleFunc("GET "+loginPath, auth.HandleLogin)
	mux.HandleFunc("GET "+callbackPath, auth.HandleCallback)
	mux.HandleFunc("POST "+logoutPath, auth.HandleLogout)
	// Accept generation only via POST with a valid session, forwarding to the configured upstream.
	mux.Handle("POST "+api.GeneratePath, auth.RequireSession(proxyGeneration(endpoint, apiToken), nil))
	// Return the standalone frontend router.
	return mux, nil
}

// RunContext serves the frontend on PORT until ctx is canceled or startup or shutdown fails.
func RunContext(ctx context.Context) error {
	// Reject a missing lifecycle context before consulting configuration.
	if ctx == nil {
		// Report the missing context to the caller.
		return tserr.Empty("context")
	}
	// Read the API origin from the environment.
	origin, err := lpsrv.RequireEnv(serviceURLEnv)
	// Fail startup without a configured upstream.
	if err != nil {
		// Return the configuration failure.
		return err
	}
	// Read the server-side API bearer token from the environment.
	apiToken, err := lpsrv.RequireEnv(apiTokenEnv)
	// Fail startup without a configured API token.
	if err != nil {
		// Return the configuration failure.
		return err
	}
	// Load and validate OIDC configuration from the environment.
	oidcCfg, err := tsoidc.ConfigFromEnv()
	// Fail startup when any OIDC setting is missing or invalid.
	if err != nil {
		// Return the sanitized OIDC configuration failure.
		return err
	}
	// Construct the OIDC authenticator before registering routes.
	auth, err := tsoidc.NewAuthenticator(oidcCfg)
	// Fail startup if the authenticator cannot be initialized.
	if err != nil {
		// Return the sanitized authenticator construction failure.
		return err
	}
	// Construct the authenticated routes with validated server-side credentials.
	handler, err := NewHandler(strings.TrimSpace(origin), strings.TrimSpace(apiToken), auth)
	// Return a startup error rather than listening with invalid configuration.
	if err != nil {
		// Preserve the safe handler construction diagnostic.
		return err
	}
	// Let the server toolkit bind PORT and drain active requests on shutdown.
	return runServer(ctx, handler, lpsrv.WithName("CommitWeb"), lpsrv.WithRequestTimeout(requestTimeout))
}
