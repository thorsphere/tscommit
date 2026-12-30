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
	"embed"         // Import the embed package to bundle frontend assets in the binary.
	"html/template" // Import the html/template package for safely escaping page configuration.
	"net/http"      // Import the net/http package to register and serve frontend routes.

	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the generation route and size limit.
	"github.com/thorsphere/tserr"                 // Import the tserr package to contextualize frontend errors.
	"github.com/thorsphere/tsoidc"                // Import the tsoidc package for session middleware.
	"github.com/thorsphere/tsweb"                 // Import the tsweb package for the shared web shell and static handlers.
)

// Static asset routes and Content Security Policy applied to all frontend responses.
const (
	cssPath       = "/assets/app.css"                                                                                                                                          // The same-origin stylesheet route.
	jsPath        = "/assets/app.js"                                                                                                                                           // The same-origin script route.
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" // The strict same-origin CSP for frontend responses.
)

// webHTML is the embedded frontend page template.
//
//go:embed assets/index.html
var webHTML string

// webAssets bundles the static frontend stylesheet and script.
//
//go:embed assets/app.css assets/app.js
var webAssets embed.FS

// webConfig holds the public API contract rendered into the frontend page.
type webConfig struct {
	GeneratePath string // The same-origin endpoint used by the form script.
	MaxBodyBytes int    // The maximum UTF-8 size of the encoded JSON request.
}

// registerWebRoutes installs the shared tsweb shell and app-specific frontend
// routes on mux behind auth, or returns an error if the embedded page template
// cannot be parsed or rendered or if shell registration fails.
func registerWebRoutes(mux *http.ServeMux, auth *tsoidc.Authenticator) error {
	// Parse the page so invalid markup expressions fail at startup.
	page, err := template.New("index").Parse(webHTML)
	// Check whether the page parsed successfully.
	if err != nil {
		// Include the failing operation in the startup error.
		return tserr.Op(&tserr.OpArgs{Op: "parse web page", Fn: "registerWebRoutes", Err: err})
	}
	// Collect rendered markup before registering any routes.
	var html bytes.Buffer
	// Render only the public API contract, never server credentials.
	if err := page.Execute(&html, webConfig{GeneratePath: api.GeneratePath, MaxBodyBytes: api.MaxBodyBytes}); err != nil {
		// Include the failing operation in the startup error.
		return tserr.Op(&tserr.OpArgs{Op: "render web page", Fn: "registerWebRoutes", Err: err})
	}
	// Build the validated login redirect handler for unauthenticated page requests.
	redirect, err := tsweb.RedirectToLogin(tsweb.DefaultLoginPath)
	// Fail startup if the login redirect cannot be constructed.
	if err != nil {
		// Return the redirect validation error.
		return err
	}
	// Register the health probe, OIDC routes, shared UI assets, and app-specific static files.
	if err := tsweb.Register(mux, tsweb.Config{
		AppName: appName,
		Auth:    auth,
		CSP:     contentPolicy,
		Assets: []tsweb.Asset{
			{
				Route:       cssPath,
				FS:          webAssets,
				File:        "assets/app.css",
				ContentType: "text/css; charset=utf-8",
			},
			{
				Route:       jsPath,
				FS:          webAssets,
				File:        "assets/app.js",
				ContentType: "text/javascript; charset=utf-8",
			},
		},
	}); err != nil {
		// Do not serve a partial frontend when shell registration fails.
		return err
	}
	// Serve the rendered page only at the root behind session auth so unknown URLs return 404.
	mux.Handle("GET /{$}", auth.RequireSession(tsweb.StaticBytesHandler("text/html; charset=utf-8", html.Bytes(), contentPolicy, "no-store"), redirect))
	// Return success after all frontend routes are installed.
	return nil
}
