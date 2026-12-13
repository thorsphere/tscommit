// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package web

// Import packages
import (
	"bytes"         // Import the bytes package to forward the original request body.
	"context"       // Import the context package to detect timeouts and cancellations.
	"encoding/json" // Import the json package to validate the upstream response.
	"errors"        // Import the errors package for oversized body and timeout detection.
	"io"            // Import the io package for bounded body reads.
	"mime"          // Import the mime package to check the incoming media type.
	"net/http"      // Import the net/http package for requests and responses.
	"os"            // Import the os package to identify net/os timeouts.
	"strings"       // Import the strings package to parse bearer credentials and validate results.

	"github.com/thorsphere/lpsrv"                 // Import the lpsrv package for bearer token validation.
	"github.com/thorsphere/tsaiclient"            // Import the tsaiclient package for the upstream response contract.
	"github.com/thorsphere/tscommit/internal/api" // Import the api package for the request size limit.
	"github.com/thorsphere/tslog"                 // Import the tslog package for sanitized diagnostics.
)

// maxResponseBytes limits the amount of upstream response data buffered by the frontend.
const maxResponseBytes = 128 << 10

// upstreamClient sends generation requests within the API's time budget and never follows redirects.
var upstreamClient = &http.Client{
	Timeout: upstreamTime,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		// Do not resend the bearer credential or diff, even to another path on the same host.
		return http.ErrUseLastResponse
	},
}

// sendRequest forwards a request to the API. Tests replace it to avoid external HTTP calls.
var sendRequest = upstreamClient.Do

// extractBearerToken parses a single RFC 6750 Bearer credential from h and
// validates its token syntax, returning the token or false if absent,
// duplicated, or invalid.
func extractBearerToken(h http.Header) (string, bool) {
	// Read all credential values to reject ambiguous requests.
	credentials := h.Values("Authorization")
	// Require exactly one Authorization header.
	if len(credentials) != 1 {
		// Reject missing or duplicated authorization headers.
		return "", false
	}
	// Separate the scheme from the credential value.
	scheme, value, found := strings.Cut(credentials[0], " ")
	// Treat the authorization scheme as case insensitive.
	if !found || !strings.EqualFold(scheme, "Bearer") {
		// Reject non-Bearer schemes or headers without a separator.
		return "", false
	}
	// Normalize additional spaces between the scheme and credential.
	token := strings.TrimLeft(value, " ")
	// Validate token syntax locally before making any outbound call.
	if err := lpsrv.ValidateBearerToken(token); err != nil {
		// Reject malformed bearer tokens.
		return "", false
	}
	// Return the validated bearer token.
	return token, true
}

// proxyGeneration returns a handler that relays one generation request to endpoint
// without exposing upstream headers or error bodies to the browser.
func proxyGeneration(endpoint string) http.HandlerFunc {
	// Return a handler bound to the configured API endpoint.
	return func(w http.ResponseWriter, r *http.Request) {
		// Do not cache generated messages or authorization failures.
		w.Header().Set("Cache-Control", "no-store")
		// Prevent browsers from interpreting the generation response as another type.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Suppress Referer headers on any response handling.
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Extract and validate a single Bearer token locally.
		token, ok := extractBearerToken(r.Header)
		// Reject missing or invalid bearer credentials without making an outbound call.
		if !ok {
			// Advertise the authentication scheme expected by the frontend.
			w.Header().Set("WWW-Authenticate", "Bearer")
			// Return a generic challenge without the supplied token.
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			// Stop before reading the request body.
			return
		}
		// Require JSON instead of accepting a cross-origin HTML form submission.
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		// Reject any other media type before reading the request.
		if err != nil || mediaType != "application/json" {
			// Return the unsupported media type status.
			http.Error(w, http.StatusText(http.StatusUnsupportedMediaType), http.StatusUnsupportedMediaType)
			// Stop before forwarding the request.
			return
		}
		// Preserve the encoded body exactly while applying the API's byte budget locally.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.MaxBodyBytes))
		// Reject unreadable or oversized payloads before reaching the API.
		if err != nil {
			// Default to a malformed body response for read failures.
			status := http.StatusBadRequest
			// Distinguish a size-limit error from an incomplete request.
			if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
				// Report the shared body limit without forwarding the request.
				status = http.StatusRequestEntityTooLarge
			}
			// Write the public HTTP error without exposing read details.
			http.Error(w, http.StatusText(status), status)
			// Stop before creating the upstream request.
			return
		}
		// Create a fresh request that inherits cancellation but does not copy browser headers or URL parameters.
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
		// Report construction failures without echoing the endpoint.
		if err != nil {
			// Return a gateway error using sanitized diagnostics.
			writeGatewayError(w, err)
			// Stop before calling the API.
			return
		}
		// Forward only the credential, expected request content type, and JSON accept header.
		req.Header.Set("Authorization", "Bearer "+token)
		// Identify the request body as JSON.
		req.Header.Set("Content-Type", "application/json")
		// Advertise that the proxy expects a JSON response.
		req.Header.Set("Accept", "application/json")
		// Forward the request through the outbound HTTP seam.
		res, err := sendRequest(req)
		// Convert transport errors to sanitized gateway errors.
		if err != nil {
			// Report the failure without forwarding the transport diagnostic.
			writeGatewayError(w, err)
			// Stop without reading a response body.
			return
		}
		// Close the upstream connection body regardless of the result.
		defer func() {
			// Report cleanup failures without logging upstream data.
			if err := res.Body.Close(); err != nil {
				// Log a fixed diagnostic.
				tslog.Warn("could not close commit API response body")
			}
		}()
		// Relay selected API failures without exposing its body or headers.
		switch res.StatusCode {
		case http.StatusUnauthorized:
			// Preserve the Bearer challenge without trusting the upstream header.
			w.Header().Set("WWW-Authenticate", "Bearer")
			// Use the same sanitized response handling as other recognized errors.
			fallthrough
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusGatewayTimeout:
			// Report the recognized API failure using standard status text.
			http.Error(w, http.StatusText(res.StatusCode), res.StatusCode)
			// Stop before reading the upstream error body.
			return
		case http.StatusOK:
			// Continue to validate the success response.
		default:
			// Map redirects and unexpected statuses to a generic gateway failure.
			writeGatewayError(w, nil)
			// Stop without forwarding upstream headers or content.
			return
		}
		// Buffer at most one byte beyond the response limit to detect oversize results.
		data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
		// Handle failed or oversized reads before writing any response to the browser.
		if err != nil || len(data) > maxResponseBytes {
			// Return a generic gateway error or timeout.
			writeGatewayError(w, err)
			// Stop before parsing the response.
			return
		}
		// Decode the standard API response before releasing it to the browser.
		var result tsaiclient.JSONResult
		// Require a single complete commit message.
		if err := json.Unmarshal(data, &result); err != nil || result.Truncated || len(result.Envelope.Findings) != 1 || strings.TrimSpace(result.Envelope.Findings[0]) == "" {
			// Return a generic error rather than exposing malformed upstream content.
			writeGatewayError(w, nil)
			// Stop before sending the malformed response.
			return
		}
		// Send the validated JSON response with the API's existing schema.
		lpsrv.WriteJSON(w, r, http.StatusOK, result)
	}
}

// writeGatewayError sends a generic upstream failure or timeout without exposing err.
func writeGatewayError(w http.ResponseWriter, err error) {
	// Default to a bad gateway when the API cannot be used.
	status := http.StatusBadGateway
	// Identify timeouts from the upstream request, context deadline, or body read.
	if os.IsTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
		// Distinguish a timeout from another gateway failure.
		status = http.StatusGatewayTimeout
	}
	// Log only a fixed status description, not the upstream data.
	tslog.Warn(http.StatusText(status))
	// Write the standard status text to the browser.
	http.Error(w, http.StatusText(status), status)
}
