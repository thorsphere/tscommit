// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package git_test

// Imports for testing.
import (
	"context" // Import the context package for context handling.
	"errors"  // Import the errors package for error handling.
	"fmt"     // Import the fmt package for formatting.
	"io"      // Import the io package for I/O.
	"slices"  // Import the slices package for slice equality.
	"strings" // Import the strings package for string handling.
	"testing" // Import the testing package for testing.

	"github.com/thorsphere/tscommit/internal/git" // Import the git package under test.
	"github.com/thorsphere/tserr"                 // Import the tserr package for error handling.
)

// fakeGit implements the git execution seam without a git binary.
type fakeGit struct {
	args   [][]string // recorded git argument lists
	out    string     // fake stdout output
	errOut string     // fake stderr output
	err    error      // fake command error
}

// run records the args and replays the canned stdout/stderr/error.
func (f *fakeGit) run(_ context.Context, stdout, stderr io.Writer, args ...string) error {
	// Record the args.
	f.args = append(f.args, append([]string(nil), args...))
	// If there is canned stdout, write it.
	if f.out != "" {
		// Write the canned stdout.
		if _, err := io.WriteString(stdout, f.out); err != nil {
			// Return the error, if any.
			return tserr.Op(&tserr.OpArgs{Op: "WriteString", Fn: "fakeGit", Err: err})
		}
	}
	// If there is canned stderr, write it.
	if f.errOut != "" {
		// Write the canned stderr.
		if _, err := io.WriteString(stderr, f.errOut); err != nil {
			// Return the error, if any.
			return tserr.Op(&tserr.OpArgs{Op: "WriteString", Fn: "fakeGit", Err: err})
		}
	}
	// Return the error, if any.
	return f.err
}

// useFakeGit swaps the git seam for the duration of the test.
// Tests using it must not call t.Parallel.
func useFakeGit(t *testing.T, f *fakeGit) {
	// Mark the test function as test helper function.
	t.Helper()
	// Swap the git seam for the duration of the test.
	// Register the returned function as a test cleanup function to
	// undo the swap.
	t.Cleanup(git.SetExecGit(f.run))
}

// wantGitArgs fails the test unless git was invoked exactly once with want.
func wantGitArgs(t *testing.T, got [][]string, want []string) {
	// Mark the test function as test helper function.
	t.Helper()
	// If git was not invoked exactly once with the expected args, fail the test.
	if len(got) != 1 || !slices.Equal(got[0], want) {
		t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "git args", Actual: fmt.Sprintf("%v", got), Want: fmt.Sprintf("%v", want)}))
	}
}

// TestStagedFiles verifies NUL-delimited staged path parsing, empty staging,
// and git failure wrapping.
func TestStagedFiles(t *testing.T) {
	// Define the test cases.
	cases := []struct {
		name        string   // The scenario name.
		out         string   // The fake git stdout output.
		errOut      string   // The fake git stderr output.
		err         error    // The fake git command error.
		want        []string // The expected staged file paths.
		wantErr     bool     // Whether an error is expected.
		wantErrText string   // Text the returned error must contain.
	}{
		{"single file", "a.go\x00", "", nil, []string{"a.go"}, false, ""},
		{"multiple files with spaces", "dir/first file.go\x00b.go\x00", "", nil, []string{"dir/first file.go", "b.go"}, false, ""},
		{"empty output", "", "", nil, nil, true, "git staged changes"},
		{"only null bytes", "\x00\x00", "", nil, nil, true, "git staged changes"},
		{"command failure with stderr", "", "fatal: not a git repository\n", errors.New("exit status 128"), nil, true, "fatal: not a git repository"},
	}
	// Run the test cases.
	for _, tc := range cases {
		// Execute each case as a subtest.
		t.Run(tc.name, func(t *testing.T) {
			// Create a fake git returning the canned output and error.
			fake := &fakeGit{out: tc.out, errOut: tc.errOut, err: tc.err}
			// Swap the git seam for the duration of the subtest.
			useFakeGit(t, fake)
			// List the staged files.
			got, err := git.StagedFiles(context.Background())
			// Check the error presence against expectation.
			if (err != nil) != tc.wantErr {
				// Report any unexpected error presence mismatch.
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "StagedFiles error", Actual: fmt.Sprintf("%v", err != nil), Want: fmt.Sprintf("%v", tc.wantErr)}))
			}
			// Check the parsed paths against expectation.
			if !slices.Equal(got, tc.want) {
				// Report any mismatch in parsed paths.
				t.Errorf("StagedFiles = %q, want %q", got, tc.want)
			}
			// Verify the expected diagnostic text is present on failure.
			if tc.wantErrText != "" && err != nil && !strings.Contains(err.Error(), tc.wantErrText) {
				// Report missing diagnostic text.
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "StagedFiles error text", Actual: err.Error(), Want: tc.wantErrText}))
			}
			// Verify git was invoked once with NUL-delimited staged name flags.
			wantGitArgs(t, fake.args, []string{"diff", "--staged", "--name-only", "-z"})
		})
	}
}

// TestStagedDiff tests StagedDiff: pass-through, character truncation,
// path and maxLen validation, the empty-staged error, and command failure.
func TestStagedDiff(t *testing.T) {
	// Define a long string.
	long := strings.Repeat("x", 100)
	// The staged diff size limit.
	maxDiffChars := 30000
	// Define the test cases.
	cases := []struct {
		name           string
		path           string
		out            string
		errOut         string
		err            error
		maxLen         int
		want           string
		wantErr        bool
		wantErrText    string
		wantNoGitCalls bool // When set, git must not be invoked at all.
	}{
		{"passthrough", "x.go", "diff --git a/x b/x\n", "", nil, maxDiffChars, "diff --git a/x b/x\n", false, "", false},
		{"exact fit", "x.go", "12345", "", nil, 5, "12345", false, "", false},
		{"truncated", "x.go", long, "", nil, 40, long[:40] + "\n... (truncated)", false, "", false},
		// Truncation counts characters: 3 runes fit exactly in 3.
		{"exact fit multibyte", "x.go", "ééé", "", nil, 3, "ééé", false, "", false},
		// Truncation cuts at the character boundary, never mid-rune.
		{"truncated multibyte", "x.go", "ééé", "", nil, 2, "éé" + "\n... (truncated)", false, "", false},
		// An empty path is rejected before git runs.
		{"empty path", "", "", "", nil, maxDiffChars, "", true, "git staged file path", true},
		// A negative maxLen is rejected before git runs.
		{"negative maxLen", "x.go", "", "", nil, -1, "", true, "maxLen", true},
		// A zero maxLen truncates to just the marker; the diff is non-empty.
		{"zero maxLen", "x.go", "x", "", nil, 0, "\n... (truncated)", false, "", false},
		{"empty staged", "x.go", "", "", nil, maxDiffChars, "", true, "", false},
		{"command failure", "x.go", "", "", errors.New("exit status 128"), maxDiffChars, "", true, "", false},
		// git's diagnostic text must survive into the wrapped error.
		{"failure with stderr", "x.go", "", "fatal: not a git repository\n", errors.New("exit status 128"), maxDiffChars, "", true, "fatal: not a git repository", false},
	}
	// Run the tests.
	for _, tc := range cases {
		// Run the test.
		t.Run(tc.name, func(t *testing.T) {
			// Create a fake git.
			fake := &fakeGit{out: tc.out, errOut: tc.errOut, err: tc.err}
			// Swap the git seam for the duration of the test.
			useFakeGit(t, fake)
			// Run the staged diff.
			got, err := git.StagedDiff(context.Background(), tc.path, tc.maxLen)
			// if the error state doesn't match, the test fails
			if (err != nil) != tc.wantErr {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "StagedDiff error", Actual: fmt.Sprintf("%v", err != nil), Want: fmt.Sprintf("%v", tc.wantErr)}))
			}
			// if the diff differs from the expectation, the test fails
			if got != tc.want {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "StagedDiff", Actual: got, Want: tc.want}))
			}
			// if the invocation expectation is wrong, the test fails
			if tc.wantNoGitCalls {
				// The guard must reject invalid inputs without invoking git.
				if len(fake.args) != 0 {
					t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "git args", Actual: fmt.Sprintf("%v", fake.args), Want: "no calls"}))
				}
			} else {
				// if the git invocation is wrong, the test fails
				wantArgs := []string{"diff", "--staged", "-W", "--", ":(top)" + tc.path}
				wantGitArgs(t, fake.args, wantArgs)
			}
			// if the diagnostic text is missing from the error, the test fails
			if tc.wantErrText != "" && err != nil && !strings.Contains(err.Error(), tc.wantErrText) {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "StagedDiff error text", Actual: err.Error(), Want: tc.wantErrText}))
			}
		})
	}
}

// TestCommit verifies Git invocation, summary logging, and failure diagnostics.
func TestCommit(t *testing.T) {
	// Define representative Git output and a command failure.
	const summary = "[main 1f9d2f1] feat: xyz\n 1 file changed" // The multiline commit summary.
	// Reuse the command failure to verify that wrapping preserves it.
	failure := errors.New("exit status 1")
	// Define the test cases.
	cases := []struct {
		name          string // The case name.
		path          string // The file path passed to Commit.
		out           string // The Git stdout text.
		err           error  // The Git command error.
		wantLog       string // The expected Info summary, or empty for no record.
		wantEmptyPath bool   // Whether Commit must reject an empty path before running git.
	}{
		{"summary", "x.go", summary + "\n", nil, summary, false},
		{"empty stdout", "x.go", "", nil, "", false},
		{"blank stdout", "x.go", " \n", nil, "", false},
		{"failure with stdout", "x.go", "nothing to commit\n", failure, "", false},
		{"failure without stdout", "x.go", "", failure, "", false},
		{"empty path", "", "", nil, "", true},
	}
	// Run the tests.
	for _, tc := range cases {
		// Run the test.
		t.Run(tc.name, func(t *testing.T) {
			// Create a fake git.
			fake := &fakeGit{out: tc.out, err: tc.err}
			// Swap the git seam for the duration of the test.
			useFakeGit(t, fake)
			// Record summary logs without writing to the terminal.
			var logs []string
			// Install the logging seam and restore it after the case.
			t.Cleanup(git.SetLogCommitOutput(func(msg string) {
				// Record each logged message.
				logs = append(logs, msg)
			}))
			// Run the commit.
			err := git.Commit(context.Background(), tc.path, "feat: xyz")
			// Handle empty-path rejection separately from git execution cases.
			if tc.wantEmptyPath {
				// Expect an error naming the empty commit file path.
				if err == nil {
					t.Error(tserr.NilFailed("Commit"))
				} else if !strings.Contains(err.Error(), "git commit file path") {
					t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "Commit error text", Actual: err.Error(), Want: "git commit file path"}))
				}
				// Verify git was never invoked.
				if len(fake.args) != 0 {
					t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "git args", Actual: fmt.Sprintf("%v", fake.args), Want: "no calls"}))
				}
				// Skip the execution assertions below.
				return
			}
			// Check that success returns no error and a failure preserves its cause and diagnostic.
			switch {
			case tc.err == nil && err != nil:
				t.Error(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "Commit", Err: err}))
			case tc.err != nil && err == nil:
				t.Error(tserr.NilFailed("Commit"))
			case tc.err != nil && !errors.Is(err, tc.err):
				t.Errorf("Commit error %v does not wrap %v", err, tc.err)
			case tc.err != nil && !strings.Contains(err.Error(), strings.TrimSpace(tc.out)):
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "Commit error text", Actual: err.Error(), Want: strings.TrimSpace(tc.out)}))
			}
			// Expect no log when no successful summary is available.
			var wantLogs []string
			// Otherwise expect exactly one record preserving the multiline summary.
			if tc.wantLog != "" {
				wantLogs = []string{tc.wantLog}
			}
			// Verify the complete set of log records.
			if !slices.Equal(logs, wantLogs) {
				t.Errorf("Commit logs = %q, want %q", logs, wantLogs)
			}
			// Verify that Git received the path-scoped commit arguments.
			wantGitArgs(t, fake.args, []string{"commit", "-m", "feat: xyz", "--", ":(top)" + tc.path})
		})
	}
}
