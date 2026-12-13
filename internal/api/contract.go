// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// Package api defines the generation contract shared by the API, CLI, and web frontend.
package api

// Generation endpoint and request size limit.
const (
	GeneratePath = "/commit/generate" // The endpoint for generating a message from a diff.
	MaxBodyBytes = 128 << 10          // The maximum encoded request size in bytes (128 KiB).
)

// GenerateRequest holds the JSON payload for commit message generation.
type GenerateRequest struct {
	Diff string `json:"diff"` // The unified git diff to summarize.
}
