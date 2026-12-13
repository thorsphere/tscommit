// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// Package main starts the standalone Cloud Run web frontend for tscommit.
package main

// Import packages
import (
	"context"   // Import the context package for graceful shutdown coordination.
	"os"        // Import the os package for interrupt and exit handling.
	"os/signal" // Import the os/signal package for signal notification.
	"syscall"   // Import the syscall package for SIGTERM.

	"github.com/thorsphere/tscommit/internal/web" // Import the web package for the frontend lifecycle.
	"github.com/thorsphere/tslog"                 // Import the tslog package for structured logging.
)

// main serves the frontend until interrupted and exits non-zero on failure.
func main() {
	// Cancel the service context when Cloud Run sends SIGTERM or a user interrupts it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// Release signal notification resources when the service exits normally.
	defer stop()
	// Run the frontend until shutdown or failure.
	if err := web.RunContext(ctx); err != nil {
		// Log the failure without revealing any user-supplied token or diff.
		tslog.Error(err)
		// Report unsuccessful execution to the platform.
		os.Exit(1)
	}
}
