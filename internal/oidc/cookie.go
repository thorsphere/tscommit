// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// cookie.go implements stateless OIDC login transaction and session cookies.
// It derives separate 32-byte keys from the session secret via HMAC-SHA256
// domain separation, encrypts login transactions with AES-256-GCM, and signs
// session payloads with HMAC-SHA256.

package oidc

// Import packages
import (
	"crypto/aes"      // Import the crypto/aes package for AES-256 block encryption.
	"crypto/cipher"   // Import the crypto/cipher package for GCM authenticated encryption.
	"crypto/hmac"     // Import the crypto/hmac package for key derivation and session signing.
	"crypto/rand"     // Import the crypto/rand package for generating GCM nonces.
	"crypto/sha256"   // Import the crypto/sha256 package for HMAC-SHA256.
	"encoding/base64" // Import the encoding/base64 package for cookie value encoding.
	"encoding/json"   // Import the encoding/json package for marshaling cookie payloads.
	"net/http"        // Import the net/http package for constructing HTTP cookies.
	"strings"         // Import the strings package for splitting signed cookie values.
	"time"            // Import the time package for cookie lifetimes and expiration checks.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized cookie errors.
)

// Cookie names, domain separation labels, and lifetime limits.
const (
	txCookieHTTPSName      = "__Host-tscommit_oidc_tx"  // The login transaction cookie name on HTTPS.
	txCookieHTTPName       = "tscommit_oidc_tx"         // The login transaction cookie name on loopback HTTP.
	sessionCookieHTTPSName = "__Host-tscommit_session"  // The session cookie name on HTTPS.
	sessionCookieHTTPName  = "tscommit_session"         // The session cookie name on loopback HTTP.
	txKeyDomain            = "tscommit-oidc-tx-v1"      // The HMAC label for deriving the AES-256-GCM key.
	sessionKeyDomain       = "tscommit-oidc-session-v1" // The HMAC label for deriving the session HMAC key.
	txCookieTTL            = 10 * time.Minute           // The lifetime of an in-flight OIDC login transaction.
)

// now returns the current time for cookie timestamps. Tests replace it for deterministic timing.
var now = time.Now

// randRead fills b with cryptographically random bytes. Tests replace it for deterministic nonces.
var randRead = rand.Read

// txPayload holds the short-lived OIDC login transaction stored in the encrypted cookie.
type txPayload struct {
	State        string `json:"state"`         // The CSRF state parameter bound to the login flow.
	Nonce        string `json:"nonce"`         // The ID token nonce bound to the login flow.
	CodeVerifier string `json:"code_verifier"` // The PKCE S256 verifier kept confidential via encryption.
	Exp          int64  `json:"exp"`           // The Unix expiration timestamp of the transaction.
}

// sessionPayload holds the authenticated session claims stored in the signed cookie.
type sessionPayload struct {
	Sub string `json:"sub"` // The authenticated subject identifier from the verified ID token.
	Exp int64  `json:"exp"` // The Unix expiration timestamp of the session.
}

// cookieCodec manages domain-separated keys and attributes for stateless OIDC cookies.
type cookieCodec struct {
	txKey       []byte        // The 32-byte AES-256-GCM key for login transaction cookies.
	sessionKey  []byte        // The 32-byte HMAC-SHA256 key for session cookies.
	secure      bool          // Whether cookies use Secure and the __Host- prefix.
	txName      string        // The active login transaction cookie name.
	sessionName string        // The active session cookie name.
	sessionTTL  time.Duration // The bounded lifetime of an authenticated session cookie.
}

// newCookieCodec constructs a cookieCodec with distinct HMAC-SHA256 derived keys
// for login transactions and user sessions.
func newCookieCodec(sessionSecret string, secure bool, sessionTTL time.Duration) (*cookieCodec, error) {
	// Reject session secrets shorter than the configured minimum.
	if len(sessionSecret) < minSessionSecretBytes {
		// Report the minimum length without exposing the secret.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: sessionSecretEnv, Detail: "must contain at least 32 bytes"})
	}
	// Reject non-positive session lifetimes.
	if sessionTTL <= 0 {
		// Report the invalid duration without echoing internal values.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session TTL", Detail: "must be positive"})
	}
	// Derive independent 32-byte keys via HMAC-SHA256 domain separation.
	txKey := deriveCookieKey(sessionSecret, txKeyDomain)
	sessionKey := deriveCookieKey(sessionSecret, sessionKeyDomain)
	// Select __Host- prefixed names for HTTPS and unprefixed names for loopback HTTP.
	txName := txCookieHTTPName
	sessionName := sessionCookieHTTPName
	if secure {
		// Use the strict __Host- cookie prefix over HTTPS.
		txName = txCookieHTTPSName
		sessionName = sessionCookieHTTPSName
	}
	// Return the initialized cookie codec.
	return &cookieCodec{
		txKey:       txKey,
		sessionKey:  sessionKey,
		secure:      secure,
		txName:      txName,
		sessionName: sessionName,
		sessionTTL:  sessionTTL,
	}, nil
}

// deriveCookieKey returns a 32-byte key derived from secret and domain using HMAC-SHA256.
func deriveCookieKey(secret, domain string) []byte {
	// Initialize HMAC-SHA256 keyed with the configured session secret.
	mac := hmac.New(sha256.New, []byte(secret))
	// Write the domain separation label.
	mac.Write([]byte(domain))
	// Return the 32-byte digest.
	return mac.Sum(nil)
}

// encodeTxCookie encrypts payload with AES-256-GCM and returns a login transaction cookie.
func (c *cookieCodec) encodeTxCookie(payload txPayload) (*http.Cookie, error) {
	// Require all login transaction fields to be populated.
	if payload.State == "" || payload.Nonce == "" || payload.CodeVerifier == "" {
		// Reject incomplete transaction state.
		return nil, tserr.Empty("OIDC transaction")
	}
	// Set the transaction expiration relative to the current clock.
	payload.Exp = now().Add(txCookieTTL).Unix()
	// Serialize the transaction payload as JSON.
	plaintext, err := json.Marshal(payload)
	// Fail cleanly if serialization fails.
	if err != nil {
		// Return a sanitized encoding error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction", Detail: "could not encode payload"})
	}
	// Construct the AES-256 block cipher.
	block, err := aes.NewCipher(c.txKey)
	// Fail cleanly if the cipher cannot be created.
	if err != nil {
		// Return a sanitized cipher error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction", Detail: "could not initialize cipher"})
	}
	// Wrap the block cipher in GCM authenticated encryption.
	gcm, err := cipher.NewGCM(block)
	// Fail cleanly if GCM cannot be initialized.
	if err != nil {
		// Return a sanitized cipher error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction", Detail: "could not initialize AEAD"})
	}
	// Allocate a fresh nonce of the size required by GCM.
	nonce := make([]byte, gcm.NonceSize())
	// Fill the nonce using the package randomness seam.
	if _, err := randRead(nonce); err != nil {
		// Fail closed if random bytes cannot be generated.
		return nil, tserr.NotAvailable(&tserr.NotAvailableArgs{S: "random source"})
	}
	// Encrypt and authenticate the JSON payload, binding it to the cookie name via AAD.
	sealed := gcm.Seal(nonce, nonce, plaintext, []byte(c.txName))
	// Return the encrypted login transaction cookie with strict browser attributes.
	return &http.Cookie{
		Name:     c.txName,
		Value:    base64.RawURLEncoding.EncodeToString(sealed),
		Path:     "/",
		MaxAge:   int(txCookieTTL / time.Second),
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteLaxMode,
	}, nil
}

// decodeTxCookie extracts, decrypts, and validates the login transaction cookie from r.
func (c *cookieCodec) decodeTxCookie(r *http.Request) (txPayload, error) {
	// Look up the expected login transaction cookie.
	cookie, err := r.Cookie(c.txName)
	// Fail closed when the cookie is absent.
	if err != nil || cookie.Value == "" {
		// Return a sanitized missing-cookie error.
		return txPayload{}, tserr.NotFound("OIDC transaction cookie")
	}
	// Decode the base64url ciphertext without padding.
	sealed, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	// Reject malformed cookie encodings.
	if err != nil {
		// Return a sanitized format error.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "invalid encoding"})
	}
	// Construct the AES-256 block cipher.
	block, err := aes.NewCipher(c.txKey)
	// Fail cleanly if the cipher cannot be created.
	if err != nil {
		// Return a sanitized cipher error.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "could not initialize cipher"})
	}
	// Wrap the block cipher in GCM authenticated encryption.
	gcm, err := cipher.NewGCM(block)
	// Fail cleanly if GCM cannot be initialized.
	if err != nil {
		// Return a sanitized cipher error.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "could not initialize AEAD"})
	}
	// Ensure the sealed value contains at least a full nonce and authentication tag.
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		// Reject truncated ciphertexts.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "invalid ciphertext length"})
	}
	// Split the nonce prefix from the ciphertext.
	nonce, ciphertext := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	// Decrypt and verify authenticity against the cookie name AAD.
	plaintext, err := gcm.Open(nil, nonce, ciphertext, []byte(c.txName))
	// Reject tampered, wrong-key, or wrong-cookie values.
	if err != nil {
		// Return a sanitized authentication failure.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "decryption failed"})
	}
	// Decode the decrypted JSON transaction payload.
	var payload txPayload
	// Reject malformed JSON payloads.
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		// Return a sanitized JSON decode error.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "invalid payload JSON"})
	}
	// Reject incomplete transaction payloads.
	if payload.State == "" || payload.Nonce == "" || payload.CodeVerifier == "" {
		// Return a sanitized empty-field error.
		return txPayload{}, tserr.Empty("OIDC transaction")
	}
	// Reject expired transactions.
	if now().Unix() >= payload.Exp {
		// Return a sanitized expiration error.
		return txPayload{}, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "OIDC transaction cookie", Detail: "transaction expired"})
	}
	// Return the decrypted and valid transaction payload.
	return payload, nil
}

// clearTxCookie returns an expired cookie that instructs browsers to remove the transaction cookie.
func (c *cookieCodec) clearTxCookie() *http.Cookie {
	// Match the path and security attributes so browsers reliably clear the cookie.
	return &http.Cookie{
		Name:     c.txName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// encodeSessionCookie signs a minimal session payload (sub and exp) with HMAC-SHA256
// and returns the session cookie.
func (c *cookieCodec) encodeSessionCookie(sub string) (*http.Cookie, error) {
	// Reject empty subject identifiers.
	if sub == "" {
		// Require a non-empty subject in every session cookie.
		return nil, tserr.Empty("session subject")
	}
	// Construct the minimal session payload containing only sub and exp.
	payload := sessionPayload{
		Sub: sub,
		Exp: now().Add(c.sessionTTL).Unix(),
	}
	// Marshal the session payload as JSON.
	rawPayload, err := json.Marshal(payload)
	// Fail cleanly if serialization fails.
	if err != nil {
		// Return a sanitized encoding error.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "could not encode payload"})
	}
	// Encode the payload in unpadded base64url form.
	encodedPayload := base64.RawURLEncoding.EncodeToString(rawPayload)
	// Compute the HMAC-SHA256 tag over the encoded payload.
	sig := c.signSession(encodedPayload)
	// Combine the encoded payload and base64url-encoded signature.
	value := encodedPayload + "." + base64.RawURLEncoding.EncodeToString(sig)
	// Return the signed session cookie with strict browser attributes.
	return &http.Cookie{
		Name:     c.sessionName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(c.sessionTTL / time.Second),
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteLaxMode,
	}, nil
}

// decodeSessionCookie verifies the HMAC-SHA256 signature and expiration of the
// session cookie on r, returning the authenticated subject identifier.
func (c *cookieCodec) decodeSessionCookie(r *http.Request) (string, error) {
	// Look up the expected session cookie.
	cookie, err := r.Cookie(c.sessionName)
	// Fail closed when the cookie is absent.
	if err != nil || cookie.Value == "" {
		// Return a sanitized missing-cookie error.
		return "", tserr.NotFound("session cookie")
	}
	// Split the cookie value into payload and signature segments.
	encodedPayload, encodedSig, ok := strings.Cut(cookie.Value, ".")
	// Require exactly one dot separator and non-empty segments.
	if !ok || encodedPayload == "" || encodedSig == "" || strings.Contains(encodedSig, ".") {
		// Return a sanitized format error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "invalid cookie format"})
	}
	// Decode the base64url-encoded HMAC tag.
	gotSig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	// Reject malformed signature encodings.
	if err != nil {
		// Return a sanitized signature encoding error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "invalid signature encoding"})
	}
	// Recompute the expected HMAC-SHA256 tag over the encoded payload.
	wantSig := c.signSession(encodedPayload)
	// Verify the signature in constant time.
	if !hmac.Equal(gotSig, wantSig) {
		// Reject tampered or wrong-key session cookies.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "invalid signature"})
	}
	// Decode the verified base64url JSON payload.
	rawPayload, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	// Reject malformed payload encodings.
	if err != nil {
		// Return a sanitized payload encoding error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "invalid payload encoding"})
	}
	// Unmarshal the minimal session payload.
	var payload sessionPayload
	// Reject malformed JSON payloads.
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		// Return a sanitized payload JSON error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "invalid payload JSON"})
	}
	// Reject sessions with an empty subject.
	if payload.Sub == "" {
		// Return a sanitized empty-subject error.
		return "", tserr.Empty("session subject")
	}
	// Reject expired sessions.
	if now().Unix() >= payload.Exp {
		// Return a sanitized expiration error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "session cookie", Detail: "session expired"})
	}
	// Return the authenticated subject identifier.
	return payload.Sub, nil
}

// signSession computes the HMAC-SHA256 tag over encodedPayload using the domain-separated session key.
func (c *cookieCodec) signSession(encodedPayload string) []byte {
	// Initialize HMAC-SHA256 keyed with the derived session key.
	mac := hmac.New(sha256.New, c.sessionKey)
	// Include the cookie name so signatures cannot be reused across cookie contexts.
	mac.Write([]byte(c.sessionName))
	// Separate the cookie name from the encoded payload.
	mac.Write([]byte("."))
	// Authenticate the encoded payload segment.
	mac.Write([]byte(encodedPayload))
	// Return the 32-byte HMAC digest.
	return mac.Sum(nil)
}

// clearSessionCookie returns an expired cookie that instructs browsers to remove the session cookie.
func (c *cookieCodec) clearSessionCookie() *http.Cookie {
	// Match the path and security attributes so browsers reliably clear the cookie.
	return &http.Cookie{
		Name:     c.sessionName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteLaxMode,
	}
}
