// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package cli

// Import packages
import (
	"context"      // Import the context package for cancellation-aware operations.
	"fmt"          // Import the fmt package for formatted output and error wrapping.
	"regexp"       // Import the regexp package for matching breaking change footers.
	"strconv"      // Import the strconv package for formatting floating-point cost values.
	"strings"      // Import the strings package for string trimming and formatting.
	"time"         // Import the time package for rounding elapsed durations.
	"unicode/utf8" // Import the utf8 package for counting characters (runes) in diffs.

	"github.com/thorsphere/lpcli"                 // Import the lpcli package for interactive prompting.
	"github.com/thorsphere/tsaiclient"            // Import the tsaiclient package for the structured result.
	"github.com/thorsphere/tscommit/internal/git" // Import the internal git package for git operations.
	"github.com/thorsphere/tserr"                 // Import the tserr package for error reporting.
)

// promptParams holds the candidate message and display settings for a commit prompt.
type promptParams struct {
	Message   tsaiclient.JSONResult // The candidate commit message and AI completion metadata.
	DiffChars int                   // The staged diff length in characters (runes).
	Truncated bool                  // Whether the staged diff hit the character limit.
	ShowAI    bool                  // Whether to display the AI summary header and confidence score.
}

// The choices the user can select when prompting for commit action.
const (
	choiceAccept     string = "accept"     // The default choice is to commit.
	choiceEdit       string = "edit"       // The user can also edit the message.
	choiceRegenerate string = "regenerate" // The user can also regenerate the message.
	choiceCancel     string = "cancel"     // The user can also cancel the commit.
)

// breakingWarning is the warning printed when a breaking change is detected.
const breakingWarning = "⚠ BREAKING CHANGE detected. This commit triggers a major version bump.\n\n" // The warning printed when a breaking change is detected.

// maxDiffChars is the maximum staged diff length in characters (runes)
// read by the interactive CLI workflow before applying the service byte limit.
const maxDiffChars = 100000 // The staged diff size limit.

// autoCommitConfidence is the minimum model confidence required to skip confirmation.
const autoCommitConfidence = 0.75

// breakingFooterRe matches a "BREAKING CHANGE:" or "BREAKING-CHANGE:" footer
// line (anchored to the start of a line).
var breakingFooterRe = regexp.MustCompile(`(?m)^BREAKING[- ]CHANGE:`)

// commitChoices is the set of choices the user can select when prompting for
// commit action.
var commitChoices = []lpcli.Choice{
	// The default choice is to commit.
	{Value: choiceAccept, Key: "y", Aliases: []string{"yes"}, Label: "commit", IsDefault: true},
	// The user can also edit the message.
	{Value: choiceEdit, Key: "e", Aliases: []string{"edit"}, Label: "edit"},
	// The user can also regenerate the message.
	{Value: choiceRegenerate, Key: "r", Aliases: []string{"regen", "regenerate"}, Label: "regenerate"},
	// The user can also cancel the commit.
	{Value: choiceCancel, Key: "n", Aliases: []string{"no", "c", "cancel", "q", "quit"}, Label: "cancel"},
}

// newPrompter creates the shared lpcli prompter for the tscommit CLI. It is a
// package-level seam so tests can supply a custom prompter via SetNewPrompter.
var newPrompter = func() *lpcli.Prompter {
	// Create the prompter bound to the process standard streams.
	return lpcli.NewPrompter("tscommit")
}

// selectChoice asks the user to choose one option from opts using p. It is a
// package-level seam so unit tests can exercise every prompt outcome (including
// defensive branches) without depending on terminal input.
var selectChoice = func(ctx context.Context, p *lpcli.Prompter, opts lpcli.SelectOptions) (string, error) {
	// Delegate to the prompter's interactive selection prompt.
	return p.Prompt(ctx, opts)
}

// editMessage opens initialText in the user's editor and returns the edited
// content. It is the editor seam, swapped via SetEditMessage in
// export_test.go so unit tests never launch a real editor subprocess.
var editMessage = func(ctx context.Context, p *lpcli.Prompter, initialText string) (string, error) {
	// Open the editor and wait for the user to edit the message.
	return p.Edit(ctx, initialText)
}

// stagedFiles lists the staged file paths in git index order. It is the git
// listing seam, swapped via SetStagedFiles in export_test.go so unit tests
// never run the git binary.
var stagedFiles = git.StagedFiles

// stagedDiff reads the staged git diff for path bounded to maxLen characters.
// It is the git diff seam, swapped via SetStagedDiff in export_test.go so unit
// tests never run the git binary.
var stagedDiff = git.StagedDiff

// commit creates a git commit scoped to path with the message msg. It is the
// git commit seam, swapped via SetCommit in export_test.go so unit tests never
// run the git binary.
var commit = git.Commit

// generateMessage requests a commit message for diff from the service. It is the
// generation seam, swapped via SetGenerateMessage in export_test.go so unit
// tests script generation outcomes without a network call.
var generateMessage = (*serviceClient).generate

// Run executes the tscommit workflow with a background context.
func Run() error {
	// Delegate to RunContext with a background context.
	return RunContext(context.Background())
}

// RunContext processes each staged file one by one with ctx, generating a
// commit message for its staged diff and committing it when model confidence
// is at least 75% or the user accepts it. Otherwise it offers review,
// including editing, regenerating, and canceling.
func RunContext(ctx context.Context) error {
	// Reject a missing context before reading configuration or invoking git.
	if ctx == nil {
		return tserr.Empty("context")
	}
	// Build the service client and validate its endpoint and token.
	client, err := newServiceClient()
	// Return the error if the client cannot be built.
	if err != nil {
		return err
	}
	// List all staged files to process one by one.
	files, err := stagedFiles(ctx)
	// Return the error if listing staged files fails or nothing is staged.
	if err != nil {
		return abortOr(ctx, err)
	}
	// Create the interactive prompter for the run.
	p := newPrompter()
	// Process each staged file sequentially.
	for i, path := range files {
		// Stop before processing the next file if the context was canceled.
		if ctx.Err() != nil {
			// Return an aborted error to give every cancel path the same shape.
			return tserr.Aborted("commit")
		}
		// Announce which staged file is being processed.
		fmt.Fprintf(p.Out(), "[%d/%d] %s\n", i+1, len(files), path)
		// Generate and commit the message for this file.
		if err := processFile(ctx, p, client, path); err != nil {
			// Stop on cancellation or error so callers observe the failure.
			return err
		}
	}
	// Return no error after every staged file is committed.
	return nil
}

// processFile reads the staged diff for path, generates a commit message, and
// commits only path automatically at or above autoCommitConfidence or after
// interactive confirmation.
func processFile(ctx context.Context, p *lpcli.Prompter, client *serviceClient, path string) error {
	// Read the staged git diff for path bounded to maxDiffChars characters.
	diff, err := stagedDiff(ctx, path, maxDiffChars)
	// Return the error if reading the staged diff fails.
	if err != nil {
		return abortOr(ctx, err)
	}
	// Fit the staged diff to the service's encoded request body limit.
	diff, err = fitServiceDiff(diff)
	// Return the error if sizing the request fails.
	if err != nil {
		return tserr.Op(&tserr.OpArgs{Op: "size diff", Fn: "commit service", Err: err})
	}
	// Measure the diff actually sent and check whether either limit truncated it.
	diffChars, truncated := diffInfo(diff)
	// Generate the initial commit message and completion metadata.
	res, err := generateMessage(client, ctx, diff)
	// Return the error if message generation fails.
	if err != nil {
		return abortOr(ctx, err)
	}
	// Set the initial candidate and enable the AI summary and confidence display.
	params := promptParams{
		Message:   res,
		DiffChars: diffChars,
		Truncated: truncated,
		ShowAI:    true,
	}
	// Evaluate each candidate before deciding whether to ask for review.
	for {
		// Use the unrounded score and require a fresh AI candidate with a valid confidence.
		if confidence := params.Message.Envelope.Confidence; params.ShowAI && confidence >= autoCommitConfidence && confidence <= 1 {
			// Do not start a commit if the run was canceled during generation.
			if ctx.Err() != nil {
				return tserr.Aborted("commit")
			}
			// Show the generated message and metadata without prompting for input.
			showCandidate(p, params)
			// Return any git failure without reporting success.
			if err := commit(ctx, path, params.Message.Envelope.Findings[0]); err != nil {
				return abortOr(ctx, err)
			}
			// Confirm that the local commit succeeded.
			fmt.Fprintln(p.Out(), "Committed automatically.")
			// Return no error to indicate success.
			return nil
		}
		// Ask the user what to do with the current message.
		choice, err := promptUser(ctx, p, params)
		// Return the error if prompting fails.
		if err != nil {
			return abortOr(ctx, err)
		}
		// Handle the user's choice.
		switch choice {
		case choiceAccept:
			// Create the git commit scoped to path with the current message.
			return commit(ctx, path, params.Message.Envelope.Findings[0])
		case choiceEdit:
			// Open the message in the user's editor.
			edited, err := editInEditor(ctx, p, params.Message.Envelope.Findings[0])
			// Return the error if editing fails.
			if err != nil {
				return abortOr(ctx, err)
			}
			// Adopt the user's edit as the active commit message; it is authoritative.
			params.Message.Envelope.Findings = []string{edited}
			// Omit the AI generation summary and confidence score once the user has edited the message.
			params.ShowAI = false
		case choiceRegenerate:
			// Request a fresh message and metadata for the same diff.
			res, err := generateMessage(client, ctx, diff)
			// Return the error if message generation fails.
			if err != nil {
				return abortOr(ctx, err)
			}
			// Replace the candidate message and completion metadata with the fresh result.
			params.Message = res
			// Re-enable the AI summary and confidence display for the newly generated message.
			params.ShowAI = true
		case choiceCancel:
			// Return an aborted error when the user cancels.
			return tserr.Aborted("commit")
		default:
			// Ignore an unhandled choice so the pending message survives;
			// warn the user and ask again.
			fmt.Fprintf(p.Out(), "Ignoring unhandled option %q; please choose again.\n", choice)
			// Re-prompt with the unchanged message.
			continue
		}
	}
}

// abortOr maps err to tserr.Aborted("commit") when ctx is done and the run
// was therefore aborted by the user (Ctrl-C, SIGTERM); otherwise it returns
// err unchanged so genuine failures surface as themselves. err must be
// non-nil.
func abortOr(ctx context.Context, err error) error {
	// If the context is done, the user aborted the run.
	if ctx.Err() != nil {
		// Return an aborted error to give every cancel path the same shape.
		return tserr.Aborted("commit")
	}
	// Return the original error to indicate a genuine failure.
	return err
}

// warnBreakingChange prints a prominent warning when msg contains a
// Conventional Commits breaking-change marker.
func warnBreakingChange(p *lpcli.Prompter, msg string) {
	// If the message contains a breaking change marker, print a prominent
	// warning.
	if hasBreakingChange(msg) {
		fmt.Fprint(p.Out(), breakingWarning)
	}
}

// diffInfo returns the staged diff character count and reports whether diff
// carries the truncation marker appended by git.StagedDiff. When truncated,
// the marker itself is excluded from diffChars so the count reflects the
// actual diff characters sent to the model.
func diffInfo(diff string) (diffChars int, truncated bool) {
	// Strip the truncation marker when present to measure only the diff content.
	trimmed, wasTruncated := strings.CutSuffix(diff, git.TruncatedSuffix)
	// Return the character (rune) count and truncation status.
	return utf8.RuneCountInString(trimmed), wasTruncated
}

// formatSummary returns the single-line generation summary header for params:
// the diff character count with an optional truncation indicator, the serving
// model with configured reasoning effort in parentheses, billed tokens, and
// cost in USD, followed by the total completion duration when available.
func formatSummary(params promptParams) string {
	// Include the truncation tag only when the staged diff was truncated.
	truncTag := ""
	// Append the truncation tag when params.Truncated is true.
	if params.Truncated {
		// Mark that the staged diff hit the character limit.
		truncTag = " (Truncated)"
	}
	// Fall back to n/a when the provider did not report a serving model.
	model := params.Message.Model
	// Replace an empty model identifier with the fallback label.
	if model == "" {
		// Indicate that no serving model was reported.
		model = "n/a"
	}
	// Read the configured effort for this completion, not the effort the provider used.
	effort := params.Message.ReasoningEffort
	// Fall back to n/a when the response has no configured effort.
	if effort == "" {
		// Indicate that no configured effort is available.
		effort = "n/a"
	}
	// Render the cost in USD without scientific notation.
	cost := "$" + strconv.FormatFloat(params.Message.Usage.Cost, 'f', -1, 64)
	// Assemble the compact summary header with the reasoning effort after the model name.
	summary := fmt.Sprintf("Diff: %d%s chars | Model: %s (%s) | Tokens: %d | Cost: %s", params.DiffChars, truncTag, model, effort, params.Message.Usage.TotalTokens, cost)
	// Omit elapsed time if an older service did not report it.
	if elapsed := params.Message.Elapsed; elapsed > 0 {
		// Round to at most one fractional digit in the unit used by Duration.String.
		switch {
		case elapsed >= time.Second:
			// Round the seconds component to tenths of a second.
			elapsed = elapsed.Round(time.Second / 10)
			// Drop excess precision if rounding saturated at the maximum duration.
			elapsed = elapsed.Truncate(time.Second / 10)
		case elapsed >= time.Millisecond:
			// Round to tenths of a millisecond.
			elapsed = elapsed.Round(time.Millisecond / 10)
		case elapsed >= time.Microsecond:
			// Round to tenths of a microsecond; nanoseconds already use whole numbers.
			elapsed = elapsed.Round(time.Microsecond / 10)
		}
		// Append the rounded duration with human-readable units.
		summary += " | Elapsed: " + elapsed.String()
	}
	// Return the summary with all available generation metadata.
	return summary
}

// showCandidate displays the candidate from params, its AI metadata when
// available, and a warning if the message declares a breaking change.
func showCandidate(p *lpcli.Prompter, params promptParams) {
	// Show the AI generation summary before the commit message when enabled.
	if params.ShowAI {
		// Print the compact summary header followed by a blank line.
		fmt.Fprintf(p.Out(), "%s\n\n", formatSummary(params))
	}
	// Show the candidate commit message.
	fmt.Fprintln(p.Out(), params.Message.Envelope.Findings[0])
	// Separate the message from the metadata, warning, and prompt for readability.
	fmt.Fprintln(p.Out())
	// Display the AI confidence score when the message came from the model.
	if params.ShowAI {
		// Print the confidence score as a rounded integer percentage.
		fmt.Fprintf(p.Out(), "Confidence: %.0f%%\n\n", params.Message.Envelope.Confidence*100)
	}
	// Warn the user if the message contains a breaking-change marker.
	warnBreakingChange(p, params.Message.Envelope.Findings[0])
}

// promptUser displays the candidate from params and returns the user's
// selected choice, or an empty choice and an error if prompting fails.
func promptUser(ctx context.Context, p *lpcli.Prompter, params promptParams) (string, error) {
	// Display the candidate before asking for a choice.
	showCandidate(p, params)
	// Ask the user what to do via the selection seam.
	choice, err := selectChoice(ctx, p, lpcli.SelectOptions{
		Message: "Apply this commit?",
		Choices: commitChoices,
	})
	// If prompting fails (including a user interrupt), return an empty
	// choice and the error; the caller normalizes user aborts.
	if err != nil {
		return "", err
	}
	// Return the selected choice value and nil, to indicate success.
	return choice, nil
}

// editInEditor opens initialText in the user's editor and returns the edited
// content, or an error if the user cancels or leaves the editor empty.
func editInEditor(ctx context.Context, p *lpcli.Prompter, initialText string) (string, error) {
	// Open the editor and wait for the user to edit the message.
	edited, err := editMessage(ctx, p, initialText)
	// If the user cancels, return an error.
	if err != nil {
		return "", err
	}
	// If the user leaves the editor empty, return an error; otherwise return the edited message.
	return checkEdited(edited)
}

// checkEdited returns edited unchanged, or an error if the user left it empty
// (only whitespace).
func checkEdited(edited string) (string, error) {
	// If the message is empty after trimming, return an error.
	if strings.TrimSpace(edited) == "" {
		return "", tserr.Empty("commit message after edit")
	}
	// Return the edited message and nil, to indicate success.
	return edited, nil
}

// hasBreakingChange reports whether msg declares a breaking change via the
// "!" header marker or a "BREAKING CHANGE:" footer.
// It ignores trailing newlines (git convention), matching validateMessage.
func hasBreakingChange(msg string) bool {
	// Ignore trailing newlines (git convention), matching validateMessage.
	msg = strings.TrimRight(msg, "\n")
	// Split the message into header and remainder.
	header, _, _ := strings.Cut(msg, "\n")
	// Check for the breaking-change marker: a "!" immediately before the
	// ": " separator (e.g. "feat!: x" or "feat(api)!: x"). This ignores
	// exclamation marks elsewhere in the description.
	if i := strings.Index(header, ": "); strings.HasSuffix(header[:max(i, 0)], "!") {
		return true
	}
	// Otherwise check for a "BREAKING CHANGE:" footer line.
	return breakingFooterRe.MatchString(msg)
}
