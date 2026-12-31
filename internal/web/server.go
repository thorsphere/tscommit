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
	"strings"  // Import the strings package for trimming environment values.
	"time"     // Import the time package for timeout margins.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for Cloud Run lifecycle, origin parsing, and CSRF middleware.
	"github.com/thorsphere/tscommit"              // Import the tscommit package for the generation time budget.
	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the upstream generation path.
	"github.com/thorsphere/tserr"                 // Import the tserr package for configuration errors.
	"github.com/thorsphere/tsoidc"                // Import the tsoidc package for authentication handlers and middleware.
)

// Frontend environment variables and request budgets.
const (
	appName        = "tscommit"                                    // The display name rendered on the shared signed-out page.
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
	// Validate and canonicalize the upstream service origin.
	base, err := lpsrv.ParseServiceOrigin(serviceURLEnv, origin)
	// Return the sanitized validation error when the origin violates the contract.
	if err != nil {
		// Propagate the sanitized origin error.
		return "", err
	}
	// Append the shared upstream generation route to the canonical origin.
	return base + api.GeneratePath, nil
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
	// Wrap the generation proxy with same-origin CSRF validation and baseline security headers.
	proxyHandler, err := lpsrv.RequireSameOrigin(proxyGeneration(endpoint, apiToken), lpsrv.SameOriginConfig{})
	// Fail construction if the CSRF middleware cannot be initialized.
	if err != nil {
		// Return the middleware construction error.
		return nil, err
	}
	// Allocate a router isolated from the API server.
	mux := http.NewServeMux()
	// Install the shared web shell, OIDC routes, health probe, and embedded frontend assets.
	if err := registerWebRoutes(mux, auth); err != nil {
		// Do not serve a partial frontend.
		return nil, err
	}
	// Accept generation only via POST with a valid session, forwarding to the configured upstream.
	mux.Handle("POST "+api.GeneratePath, auth.RequireSession(proxyHandler, nil))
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
