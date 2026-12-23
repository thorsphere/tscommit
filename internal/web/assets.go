// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// Package web serves the browser frontend for a separate tscommit API service.
package web

// Import packages
import (
	"bytes"         // Import the bytes package to render the page before serving requests.
	_ "embed"       // Import the embed package to bundle frontend assets in the binary.
	"html/template" // Import the html/template package for safely escaping page configuration.
	"io"            // Import the io package to write embedded asset contents.
	"net/http"      // Import the net/http package to register and serve frontend routes.
	"strconv"       // Import the strconv package to format exact Content-Length headers.

	"github.com/thorsphere/tscommit/internal/api"  // Import the api package for the generation route and size limit.
	"github.com/thorsphere/tscommit/internal/oidc" // Import the oidc package for session middleware.
	"github.com/thorsphere/tserr"                  // Import the tserr package to contextualize frontend errors.
	"github.com/thorsphere/tslog"                  // Import the tslog package for structured response write diagnostics.
)

// Static asset routes and Content Security Policy applied to all frontend responses.
const (
	cssPath          = "/assets/app.css"                                                                                                                                          // The same-origin stylesheet route.
	jsPath           = "/assets/app.js"                                                                                                                                           // The same-origin script route.
	faviconPath      = "/assets/favicon.svg"                                                                                                                                      // The same-origin SVG favicon route.
	signedOutPath    = "/auth/signed-out"                                                                                                                                         // The post-logout confirmation page route.
	signedOutCSSPath = "/auth/signed-out.css"                                                                                                                                     // The unauthenticated stylesheet route for the signed-out page.
	contentPolicy    = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" // The strict same-origin CSP for frontend responses.
)

// webHTML is the embedded frontend page template.
//
//go:embed assets/index.html
var webHTML string

// webCSS is the embedded frontend stylesheet.
//
//go:embed assets/app.css
var webCSS string

// webJS is the embedded frontend script.
//
//go:embed assets/app.js
var webJS string

// webFavicon is the embedded SVG favicon.
//
//go:embed assets/favicon.svg
var webFavicon string

// signedOutHTML is the embedded confirmation page shown after logout.
//
//go:embed assets/signed-out.html
var signedOutHTML string

// webConfig holds the public API contract rendered into the frontend page.
type webConfig struct {
	GeneratePath string // The same-origin endpoint used by the form script.
	MaxBodyBytes int    // The maximum UTF-8 size of the encoded JSON request.
}

// registerWebRoutes installs the frontend routes on mux behind auth, or returns
// an error if the embedded page template cannot be parsed or rendered.
func registerWebRoutes(mux *http.ServeMux, auth *oidc.Authenticator) error {
	// Parse the page so invalid markup expressions fail at startup.
	page, err := template.New("index").Parse(webHTML)
	// Check whether the page parsed successfully.
	if err != nil {
		// Include the failing operation in the startup error.
		return tserr.Op(&tserr.OpArgs{Op: "parse web page", Fn: "registerWebRoutes", Err: err})
	}
	// Collect rendered markup before registering the routes.
	var html bytes.Buffer
	// Render only the public API contract, never server credentials.
	if err := page.Execute(&html, webConfig{GeneratePath: api.GeneratePath, MaxBodyBytes: api.MaxBodyBytes}); err != nil {
		// Include the failing operation in the startup error.
		return tserr.Op(&tserr.OpArgs{Op: "render web page", Fn: "registerWebRoutes", Err: err})
	}
	// Serve the page only at the root so unknown URLs still return 404.
	mux.Handle("GET /{$}", auth.RequireSession(webAsset("text/html; charset=utf-8", html.String()), redirectToLogin))
	// Serve the stylesheet from the same origin behind session auth.
	mux.Handle("GET "+cssPath, auth.RequireSession(webAsset("text/css; charset=utf-8", webCSS), redirectToLogin))
	// Serve the script from the same origin behind session auth.
	mux.Handle("GET "+jsPath, auth.RequireSession(webAsset("text/javascript; charset=utf-8", webJS), redirectToLogin))
	// Serve the static SVG favicon without auth so browsers never fall back to the IdP icon.
	mux.Handle("GET "+faviconPath, webAsset("image/svg+xml", webFavicon))
	// Serve the post-logout page without auth so logout does not immediately trigger SSO re-login.
	mux.Handle("GET "+signedOutPath, webAsset("text/html; charset=utf-8", signedOutHTML))
	// Serve the shared stylesheet for the unauthenticated signed-out page.
	mux.Handle("GET "+signedOutCSSPath, webAsset("text/css; charset=utf-8", webCSS))
	// Return success after all frontend routes are installed.
	return nil
}

// webAsset returns a handler that serves content as contentType with
// security headers, exact Content-Length, and no response body for HEAD requests.
func webAsset(contentType, content string) http.HandlerFunc {
	// Precompute the byte length once since embedded assets are immutable.
	contentLength := strconv.Itoa(len(content))
	// Return a handler over the immutable asset contents.
	return func(w http.ResponseWriter, r *http.Request) {
		// Set the expected MIME type and prevent sniffing.
		w.Header().Set("Content-Type", contentType)
		// Advertise the exact body size for both GET and HEAD requests.
		w.Header().Set("Content-Length", contentLength)
		// Reject MIME type sniffing for all frontend assets.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Restrict scripts, styles, and API requests to this origin; disable form navigation and framing.
		w.Header().Set("Content-Security-Policy", contentPolicy)
		// Suppress Referer headers on all outbound navigations or subresource requests.
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Avoid reusing old frontend assets after a redeploy.
		w.Header().Set("Cache-Control", "no-store")
		// Omit the body for a HEAD request.
		if r.Method == http.MethodHead {
			// Explicitly acknowledge a successful HEAD request.
			w.WriteHeader(http.StatusOK)
			// Stop before writing asset contents.
			return
		}
		// Write the embedded asset to the response.
		if _, err := io.WriteString(w, content); err != nil {
			// Log the write failure without attempting to replace the response.
			tslog.Error(tserr.Op(&tserr.OpArgs{Op: "write web asset", Fn: "webAsset", Err: err}))
		}
	}
}
