// Copyright (c) 2026 thorsphere.
// All Rights Reserved. Use is governed by the Functional Source License v1.1
// (FSL-1.1-ALv2) that can be found in the LICENSE file.

// Package api defines the generation contract shared by the service and CLI.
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
