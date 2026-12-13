// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web

// Import packages
import (
	"context"  // Import the context package for lifecycle tests.
	"net/http" // Import the net/http package for request and server seams.

	"github.com/thorsphere/lpsrv" // Import the lpsrv package for runtime options.
)

// SetSendRequest installs fn and returns a function that restores the previous
// sender. Tests using it must not call t.Parallel.
func SetSendRequest(fn func(*http.Request) (*http.Response, error)) func() {
	// Save the original sender.
	old := sendRequest
	// Install the test sender.
	sendRequest = fn
	// Return cleanup that restores the sender.
	return func() {
		// Restore the original sender.
		sendRequest = old
	}
}

// SetRunServer installs fn and returns a function that restores the previous
// runner. Tests using it must not call t.Parallel.
func SetRunServer(fn func(context.Context, http.Handler, ...lpsrv.Option) error) func() {
	// Save the original runner.
	old := runServer
	// Install the test runner.
	runServer = fn
	// Return cleanup that restores the runner.
	return func() {
		// Restore the original runner.
		runServer = old
	}
}

// SetWebHTML installs html as the embedded page template and returns a function
// that restores the previous template. Tests using it must not call t.Parallel.
func SetWebHTML(html string) func() {
	// Save the original embedded page template.
	old := webHTML
	// Install the test template.
	webHTML = html
	// Return cleanup that restores the original template.
	return func() {
		// Restore the original template.
		webHTML = old
	}
}

// WebAsset exposes webAsset for unit tests verifying response write handling.
func WebAsset(contentType, content string) http.HandlerFunc {
	// Delegate directly to the unexported asset handler constructor.
	return webAsset(contentType, content)
}
