// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package tscommit

// Import packages
import (
	"context" // Import the context package for context handling.

	"github.com/thorsphere/tsaiclient" // Import the tsaiclient package for AI client interactions.
)

// Exports for the external test package: bridges to unexported functions.
var (
	ValidateMessage = validateMessage // Validates a generated commit message.
	BuildPrompt     = buildPrompt     // Assembles the AI prompt from the staged diff.
	PromptTemplate  = promptTemplate  // The instruction text prepended to the staged diff.
	CleanMessage    = cleanMessage    // Strips wrapper formatting from AI output.
	NewSessionID    = newSessionID    // Generates the sticky routing key for a session.
	GenMessage      = genMessage      // Generates a commit message via the AI client.
	NewClient       = newClient       // Creates the AI client for commit message generation.
)

// SetCompleteChat swaps the AI completion seam for tests and returns a restore
// function (pass it to t.Cleanup). Tests using it must not call t.Parallel.
func SetCompleteChat(fn func(ctx context.Context, client *tsaiclient.Client, req *tsaiclient.Request) (tsaiclient.JSONResult, error)) func() {
	// Save the current completion seam.
	prev := completeChat
	// Set the new completion seam.
	completeChat = fn
	// Return a function to restore the previous completion seam.
	return func() { completeChat = prev }
}
