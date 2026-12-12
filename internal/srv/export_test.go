// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package srv

// Import packages
import (
	"context"  // Import the context package for the seam signatures.
	"net/http" // Import the net/http package for the handler type.

	"github.com/thorsphere/lpsrv"      // Import the lpsrv package for the server option type.
	"github.com/thorsphere/tsaiclient" // Import the tsaiclient package for the structured result type.
	"github.com/thorsphere/tscommit"   // Import the tscommit package for the generator type.
)

// SetGenerateMessage replaces the generation seam and returns a restore function.
func SetGenerateMessage(fn func(context.Context, *tscommit.Generator, string) (tsaiclient.JSONResult, error)) func() {
	// Save the original seam.
	prev := generateMessage
	// Install the test seam.
	generateMessage = fn
	// Return a function that restores generation.
	return func() { generateMessage = prev }
}

// SetRunServer replaces the lifecycle seam and returns a restore function.
func SetRunServer(fn func(context.Context, http.Handler, ...lpsrv.Option) error) func() {
	// Save the original seam.
	prev := runServer
	// Install the test seam.
	runServer = fn
	// Return a function that restores the lifecycle runner.
	return func() { runServer = prev }
}
