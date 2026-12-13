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
)

// Frontend health route, environment variable, and request budgets.
const (
	healthPath     = "/web/healthz"                                // The frontend liveness endpoint on Cloud Run.
	serviceURLEnv  = "TSCOMMIT_SERVICE_URL"                        // The environment variable for the API origin.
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

// NewHandler returns the frontend routes for origin, or an error if the API
// origin is invalid or the embedded page cannot be rendered.
func NewHandler(origin string) (http.Handler, error) {
	// Validate the upstream origin and build the target generation endpoint.
	endpoint, err := parseUpstreamEndpoint(origin)
	// Fail construction when the origin violates the transport or URL contract.
	if err != nil {
		// Return the sanitized validation error.
		return nil, err
	}
	// Allocate a router isolated from the API server.
	mux := http.NewServeMux()
	// Install the embedded page and assets.
	if err := registerWebRoutes(mux); err != nil {
		// Do not serve a partial frontend.
		return nil, err
	}
	// Register a local liveness probe that does not call the API.
	mux.Handle(healthPath, lpsrv.HealthHandler())
	// Accept generation only via POST and only to the configured upstream.
	mux.HandleFunc("POST "+api.GeneratePath, proxyGeneration(endpoint))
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
	// Construct the routes without requiring any credential on the frontend.
	handler, err := NewHandler(strings.TrimSpace(origin))
	// Return a startup error rather than listening with invalid configuration.
	if err != nil {
		// Preserve the safe handler construction diagnostic.
		return err
	}
	// Let the server toolkit bind PORT and drain active requests on shutdown.
	return runServer(ctx, handler, lpsrv.WithName("CommitWeb"), lpsrv.WithRequestTimeout(requestTimeout))
}
