// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package git

// Import packages
import (
	"context" // Import the context package for context handling.
	"io"      // Import the io package for I/O.
)

// SetExecGit swaps the git execution seam for tests and returns a restore
// function (pass it to t.Cleanup). Tests using it must not call t.Parallel.
func SetExecGit(fn func(ctx context.Context, stdout, stderr io.Writer, args ...string) error) func() {
	// Save the current git execution seam.
	prev := execGit
	// Set the new git execution seam.
	execGit = fn
	// Return a function to restore the previous git execution seam.
	return func() { execGit = prev }
}

// SetLogCommitOutput swaps the commit summary logger and returns a restore function.
func SetLogCommitOutput(fn func(string)) func() {
	// Save the current commit summary logger.
	prev := logCommitOutput
	// Set the test logger.
	logCommitOutput = fn
	// Return a function to restore the previous logger.
	return func() { logCommitOutput = prev }
}
