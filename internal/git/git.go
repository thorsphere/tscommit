// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package git

// Import packages
import (
	"bytes"   // Import the bytes package for buffered diff and diagnostic capture.
	"context" // Import the context package for context handling.
	"fmt"     // Import the fmt package for error formatting.
	"io"      // Import the io package for I/O.
	"os"      // Import the os package for the process output streams.
	"os/exec" // Import the exec package for running git commands.
	"strings" // Import the strings package for trimming diagnostic text.

	"github.com/thorsphere/tserr" // Import the tserr package for error handling.
	"github.com/thorsphere/tslog" // Import the tslog package for structured logging.
)

// TruncatedSuffix is the marker appended by StagedDiff when the staged diff
// exceeds maxLen characters.
const TruncatedSuffix = "\n... (truncated)" // The suffix appended to truncated staged diffs.

// gitExec runs a git command with the given arguments, streaming stdout and
// stderr to the provided writers. It is a seam so unit tests can run without
// the git binary installed (swapped via SetExecGit in export_test.go).
type gitExec func(ctx context.Context, stdout, stderr io.Writer, args ...string) error

// execGit executes a real git command via os/exec. It is the one piece of
// git execution that unit tests never run: tests must not depend on the git
// binary, so they swap this seam via SetExecGit.
var execGit gitExec = func(ctx context.Context, stdout, stderr io.Writer, args ...string) error {
	// Create the git command bound to the context.
	cmd := exec.CommandContext(ctx, "git", args...)
	// Redirect the command's output to the given writers.
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// Run the command and return any error.
	return cmd.Run()
}

// runGit runs git, streaming stdout and stderr to the given writers while
// capturing stderr so failures can carry git's diagnostic text.
func runGit(ctx context.Context, stdout, stderr io.Writer, args ...string) error {
	// Capture stderr alongside the caller's writer.
	var errBuf bytes.Buffer
	// Run git and enrich any error with the captured diagnostic.
	if err := execGit(ctx, stdout, io.MultiWriter(stderr, &errBuf), args...); err != nil {
		return gitErr(err, errBuf.String())
	}
	// Return no error to indicate success.
	return nil
}

// gitErr enriches a git command error with the command's stderr output, which
// carries git's diagnostic text (e.g. "not a git repository"). The original
// error is wrapped, so errors.Is and errors.As still reach it.
func gitErr(err error, stderr string) error {
	// If git wrote no diagnostic, return the error unchanged.
	if stderr == "" {
		return err
	}
	// Otherwise, append the diagnostic text to the error.
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
}

// StagedFiles returns the staged file paths in git index order, or an error
// when listing fails or nothing is staged. Paths are parsed from
// NUL-delimited output so filenames containing spaces or special characters
// are preserved verbatim.
func StagedFiles(ctx context.Context) ([]string, error) {
	// Capture NUL-delimited staged paths from git diff.
	var out bytes.Buffer
	// Run git diff against the staging area to list changed file paths.
	if err := runGit(ctx, &out, io.Discard, "diff", "--staged", "--name-only", "-z"); err != nil {
		// Wrap the failure with git diff context.
		return nil, tserr.Op(&tserr.OpArgs{Op: "diff", Fn: "git", Err: err})
	}
	// Reject an empty staging area before splitting.
	if out.Len() == 0 {
		// Return an empty error when no staged files exist.
		return nil, tserr.Empty("git staged changes")
	}
	// Split on NUL bytes and discard the trailing empty segment.
	var files []string
	// Keep every non-empty path in the order reported by git.
	for _, entry := range strings.Split(out.String(), "\x00") {
		// Skip empty segments produced by the trailing NUL delimiter.
		if entry != "" {
			// Append the staged file path.
			files = append(files, entry)
		}
	}
	// Guard against output consisting solely of NUL bytes.
	if len(files) == 0 {
		// Return an empty error when no valid paths were parsed.
		return nil, tserr.Empty("git staged changes")
	}
	// Return the staged file paths and no error.
	return files, nil
}

// StagedDiff returns the staged diff for path, truncated to the first maxLen
// characters when it is longer, with a truncation marker appended.
// Truncation counts characters (runes), matching the display-length
// convention used by validateMessage. It returns an error if path is empty,
// nothing is staged for path, or maxLen is negative.
func StagedDiff(ctx context.Context, path string, maxLen int) (string, error) {
	// If path is empty, return an error before invoking git.
	if path == "" {
		return "", tserr.Empty("git staged file path")
	}
	// If maxLen is negative, return an error.
	if maxLen < 0 {
		return "", tserr.Higher(&tserr.HigherArgs{Var: "maxLen", Actual: int64(maxLen), LowerBound: 0})
	}
	// Capture the diff from git using the flags --staged and -W. stderr is
	// discarded: runGit attaches any diagnostic text to the returned error.
	var outDiff bytes.Buffer
	// Run git diff against the staging area for path relative to the repo root.
	if err := runGit(ctx, &outDiff, io.Discard, "diff", "--staged", "-W", "--", ":(top)"+path); err != nil {
		return "", tserr.Op(&tserr.OpArgs{Op: "diff", Fn: "git", Err: err})
	}
	// If the diff is empty, return an empty string and an error.
	if outDiff.Len() == 0 {
		return "", tserr.Empty("git staged changes")
	}
	// Truncate the diff to maxLen characters, counting runes rather than
	// bytes so multi-byte text is measured as a reader counts it and the
	// cut never splits a character.
	diff := outDiff.String()
	// If the diff exceeds maxLen characters, cut at the character boundary
	// and append the truncation marker.
	if r := []rune(diff); len(r) > maxLen {
		diff = string(r[:maxLen]) + TruncatedSuffix
	}
	// Return the diff and no error to indicate success.
	return diff, nil
}

// logCommitOutput logs the successful Git summary at Info level.
var logCommitOutput = tslog.Info

// Commit creates a git commit containing only path with the message msg and
// logs its stdout at Info level. It returns an error if path is empty.
func Commit(ctx context.Context, path, msg string) error {
	// Reject an empty path so commit is always scoped to a single file.
	if path == "" {
		return tserr.Empty("git commit file path")
	}
	// Capture stdout while keeping Git and hook diagnostics on stderr live.
	var stdout bytes.Buffer
	// Run the commit scoped to path relative to the repo root and retain any stdout diagnostic on failure.
	if err := runGit(ctx, &stdout, os.Stderr, "commit", "-m", msg, "--", ":(top)"+path); err != nil {
		// Wrap the failure with the command context and any stdout diagnostic.
		return tserr.Op(&tserr.OpArgs{Op: "commit", Fn: "git", Err: gitErr(err, strings.TrimSpace(stdout.String()))})
	}
	// Log a non-empty summary without writing raw Git stdout to the terminal.
	if summary := strings.TrimSpace(stdout.String()); summary != "" {
		// Send the summary to the Info logger.
		logCommitOutput(summary)
	}
	// Return no error to indicate success.
	return nil
}
