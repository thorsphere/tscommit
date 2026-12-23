// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// Package main is the entry point for the tscommit CLI helper, an
// interactive command-line tool that generates conventional git commit
// messages for each staged file one by one via the tscommit service and
// creates each commit automatically at 75% confidence or higher, or after
// user confirmation. It reads its configuration exclusively from
// environment variables, binds no port, and persists no local state.
package main

// Import packages
import (
	"context"   // Import the context package for context handling.
	"os"        // Import the os package for environment variable access and exit handling.
	"os/signal" // Import the os/signal package for signal handling.
	"syscall"   // Import the syscall package for signal constants.

	"github.com/thorsphere/tscommit/internal/cli" // Import the internal cli package for the tscommit workflow.
	"github.com/thorsphere/tslog"                 // Import the tslog package for logging.
)

// main is the entry point for the tscommit command-line tool.
// It sets up logging, handles signals, and runs the tscommit workflow.
func main() {
	// Suppress informational logs, including the Git summary, by default.
	level := tslog.WarnLevel
	// Enable informational logs when explicitly requested.
	if os.Getenv("TSCOMMIT_LOG_LEVEL") == "info" {
		// Include Info records alongside warnings and errors.
		level = tslog.InfoLevel
	}
	// Configure the logger before starting the workflow.
	if err := tslog.SetLevel(level); err != nil {
		// Report any logging configuration failure.
		tslog.Error(err)
		// Stop before starting the workflow.
		os.Exit(1)
	}
	// Set up a context that is canceled on interrupt signals (Ctrl+C) or termination signals.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// Ensure that the context is canceled when the program exits.
	defer stop()
	// Run the tscommit workflow with context cancellation support.
	if err := cli.RunContext(ctx); err != nil {
		// Log the error and exit with a non-zero status code.
		tslog.Error(err)
		// Exit with a non-zero status code to indicate failure.
		os.Exit(1)
	}
}
