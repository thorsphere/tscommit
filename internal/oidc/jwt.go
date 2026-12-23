// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

// jwt.go parses and verifies OpenID Connect ID token JWS signatures and claims,
// strictly binding RS*, PS*, ES*, and EdDSA algorithms to their public key
// types and curves while enforcing issuer, subject, audience, nonce, and time checks.

package oidc

// Import packages
import (
	"crypto"          // Import the crypto package for hash algorithm identifiers.
	"crypto/ecdsa"    // Import the crypto/ecdsa package for ECDSA signature verification.
	"crypto/ed25519"  // Import the crypto/ed25519 package for Ed25519 signature verification.
	"crypto/elliptic" // Import the crypto/elliptic package for curve binding checks.
	"crypto/rsa"      // Import the crypto/rsa package for RSASSA-PKCS1-v1_5 and RSASSA-PSS verification.
	"crypto/sha256"   // Import the crypto/sha256 package for SHA-256 digests.
	"crypto/sha512"   // Import the crypto/sha512 package for SHA-384 and SHA-512 digests.
	"crypto/subtle"   // Import the crypto/subtle package for constant-time nonce comparison.
	"encoding/base64" // Import the encoding/base64 package for decoding JWT segments.
	"encoding/json"   // Import the encoding/json package for decoding JWT header and claims.
	"math/big"        // Import the math/big package for decoding ECDSA r and s integers.
	"slices"          // Import the slices package for checking audience membership.
	"strings"         // Import the strings package for splitting compact JWT strings.
	"time"            // Import the time package for claim timestamp validation.

	"github.com/thorsphere/tserr" // Import the tserr package for sanitized JWT errors.
)

// jwtClockSkew bounds accepted clock drift between the provider and this service.
const jwtClockSkew = 60 * time.Second

// jwtHeader holds the subset of JWS header parameters validated for ID tokens.
type jwtHeader struct {
	Alg string `json:"alg"` // The JWS signature algorithm identifier.
	Kid string `json:"kid"` // The key identifier used to select the JWK.
}

// idTokenClaims holds the OpenID Connect ID token claims validated by this package.
type idTokenClaims struct {
	Issuer   string        `json:"iss"`   // The issuer identifier that must match the configured issuer.
	Subject  string        `json:"sub"`   // The non-empty subject identifier for the authenticated user.
	Audience audienceClaim `json:"aud"`   // The intended audience (string or array of strings).
	AZP      string        `json:"azp"`   // The authorized party claim required when multiple audiences are present.
	Nonce    string        `json:"nonce"` // The nonce binding the ID token to the login transaction.
	Exp      *numericDate  `json:"exp"`   // The expiration time in seconds since the Unix epoch.
	NBF      *numericDate  `json:"nbf"`   // The optional not-before time in seconds since the Unix epoch.
	IAT      *numericDate  `json:"iat"`   // The issued-at time in seconds since the Unix epoch.
}

// audienceClaim accepts either a single JSON string or a JSON array of strings.
type audienceClaim []string

// UnmarshalJSON decodes a JWT aud claim formatted as a string or string array.
func (a *audienceClaim) UnmarshalJSON(data []byte) error {
	// Attempt to decode a single string audience first.
	var single string
	// Accept a single string value when valid.
	if err := json.Unmarshal(data, &single); err == nil {
		// Store the single audience as a one-element slice.
		*a = audienceClaim{single}
		// Return no error on successful single-string decode.
		return nil
	}
	// Attempt to decode an array of string audiences.
	var multi []string
	// Reject values that are neither a string nor an array of strings.
	if err := json.Unmarshal(data, &multi); err != nil {
		// Return a sanitized audience format error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "aud claim must be a string or array of strings"})
	}
	// Store the decoded audience list.
	*a = audienceClaim(multi)
	// Return no error on successful array decode.
	return nil
}

// numericDate decodes a JWT NumericDate JSON number representing Unix seconds.
type numericDate int64

// UnmarshalJSON decodes a JSON integer timestamp into Unix seconds.
func (d *numericDate) UnmarshalJSON(data []byte) error {
	// Decode the raw number as an int64 Unix timestamp.
	var n int64
	// Reject non-integer or malformed timestamps.
	if err := json.Unmarshal(data, &n); err != nil {
		// Return a sanitized timestamp format error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "timestamp claim must be a numeric date"})
	}
	// Assign the parsed Unix timestamp.
	*d = numericDate(n)
	// Return no error on successful timestamp decode.
	return nil
}

// parseJWTHeader decodes and validates the JWS header of a compact ID token,
// returning the parsed header, raw signing input, decoded payload bytes, and
// decoded signature bytes.
func parseJWTHeader(rawToken string) (jwtHeader, string, []byte, []byte, error) {
	// Split the compact JWS into exactly three dot-separated segments.
	parts := strings.Split(rawToken, ".")
	// Reject tokens without header, payload, and signature segments.
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		// Return a sanitized structure error.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "token must be a compact three-part JWS"})
	}
	// Decode the base64url JWS header segment without padding.
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	// Reject malformed header encodings.
	if err != nil {
		// Return a sanitized header encoding error.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid JWT header encoding"})
	}
	// Unmarshal the JWS header fields.
	var hdr jwtHeader
	// Reject malformed header JSON.
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		// Return a sanitized header JSON error.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid JWT header JSON"})
	}
	// Explicitly reject unsecured JWTs and empty algorithms.
	if hdr.Alg == "" || strings.EqualFold(hdr.Alg, "none") {
		// Reject tokens attempting to bypass signature verification.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "unsupported signing algorithm"})
	}
	// Require a key identifier so the signature is matched to a specific JWK.
	if hdr.Kid == "" {
		// Reject tokens missing a kid header.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "missing kid header"})
	}
	// Decode the base64url JWT payload segment without padding.
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	// Reject malformed payload encodings.
	if err != nil {
		// Return a sanitized payload encoding error.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid JWT payload encoding"})
	}
	// Decode the base64url JWS signature segment without padding.
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	// Reject malformed signature encodings.
	if err != nil {
		// Return a sanitized signature encoding error.
		return jwtHeader{}, "", nil, nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid JWT signature encoding"})
	}
	// Return the parsed components and exact signing input.
	return hdr, parts[0] + "." + parts[1], payloadBytes, sigBytes, nil
}

// verifyIDToken verifies rawToken's JWS signature against key and validates all
// required OpenID Connect claims against issuer, clientID, nonce, and now.
// On success it returns the validated subject claim.
func verifyIDToken(rawToken string, key jwksKey, issuer, clientID, nonce string, now time.Time) (string, error) {
	// Parse and validate the compact JWS envelope.
	hdr, signingInput, payloadBytes, sigBytes, err := parseJWTHeader(rawToken)
	// Fail closed on malformed tokens.
	if err != nil {
		// Return the sanitized envelope error.
		return "", err
	}
	// Enforce any algorithm restriction declared on the JWK itself.
	if key.alg != "" && key.alg != hdr.Alg {
		// Reject algorithm mismatches between JWK metadata and token header.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "signing algorithm does not match JWK"})
	}
	// Verify the cryptographic signature using the strictly bound algorithm and key type.
	if err := verifyJWTSignature(hdr.Alg, key.pub, []byte(signingInput), sigBytes); err != nil {
		// Return the sanitized signature verification error.
		return "", err
	}
	// Decode the verified JWT claims payload.
	var claims idTokenClaims
	// Reject malformed claim JSON.
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		// Return a sanitized claim decode error.
		return "", tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid JWT claims JSON"})
	}
	// Validate the standard OpenID Connect claims against expected values.
	if err := validateIDTokenClaims(claims, issuer, clientID, nonce, now); err != nil {
		// Return the sanitized claim validation error.
		return "", err
	}
	// Return the verified non-empty subject identifier.
	return claims.Subject, nil
}

// verifyJWTSignature verifies sig over signingInput using pub while strictly
// binding alg to the expected Go public key type and elliptic curve.
func verifyJWTSignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) error {
	// Dispatch only on the explicitly allowed asymmetric JWS algorithms.
	switch alg {
	case "RS256":
		// Verify RSASSA-PKCS1-v1_5 with SHA-256.
		return verifyRSAPKCS1(pub, crypto.SHA256, signingInput, sig)
	case "RS384":
		// Verify RSASSA-PKCS1-v1_5 with SHA-384.
		return verifyRSAPKCS1(pub, crypto.SHA384, signingInput, sig)
	case "RS512":
		// Verify RSASSA-PKCS1-v1_5 with SHA-512.
		return verifyRSAPKCS1(pub, crypto.SHA512, signingInput, sig)
	case "PS256":
		// Verify RSASSA-PSS with SHA-256.
		return verifyRSAPSS(pub, crypto.SHA256, signingInput, sig)
	case "PS384":
		// Verify RSASSA-PSS with SHA-384.
		return verifyRSAPSS(pub, crypto.SHA384, signingInput, sig)
	case "PS512":
		// Verify RSASSA-PSS with SHA-512.
		return verifyRSAPSS(pub, crypto.SHA512, signingInput, sig)
	case "ES256":
		// Verify ECDSA on P-256 with SHA-256.
		return verifyECDSA(pub, elliptic.P256(), crypto.SHA256, 32, signingInput, sig)
	case "ES384":
		// Verify ECDSA on P-384 with SHA-384.
		return verifyECDSA(pub, elliptic.P384(), crypto.SHA384, 48, signingInput, sig)
	case "ES512":
		// Verify ECDSA on P-521 with SHA-512.
		return verifyECDSA(pub, elliptic.P521(), crypto.SHA512, 66, signingInput, sig)
	case "EdDSA":
		// Verify Ed25519 signature.
		return verifyEdDSA(pub, signingInput, sig)
	default:
		// Reject HMAC, none, or any other unsupported algorithm.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "unsupported signing algorithm"})
	}
}

// hashSigningInput computes the digest of signingInput using hash.
func hashSigningInput(hash crypto.Hash, signingInput []byte) ([]byte, error) {
	// Select the exact SHA-2 digest function.
	switch hash {
	case crypto.SHA256:
		// Compute a SHA-256 digest.
		sum := sha256.Sum256(signingInput)
		// Return the digest slice.
		return sum[:], nil
	case crypto.SHA384:
		// Compute a SHA-384 digest.
		sum := sha512.Sum384(signingInput)
		// Return the digest slice.
		return sum[:], nil
	case crypto.SHA512:
		// Compute a SHA-512 digest.
		sum := sha512.Sum512(signingInput)
		// Return the digest slice.
		return sum[:], nil
	default:
		// Reject any unexpected hash algorithm.
		return nil, tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "unsupported hash algorithm"})
	}
}

// verifyRSAPKCS1 verifies an RSASSA-PKCS1-v1_5 signature against an *rsa.PublicKey.
func verifyRSAPKCS1(pub crypto.PublicKey, hash crypto.Hash, signingInput, sig []byte) error {
	// Require an RSA public key for RS* algorithms.
	rsaPub, ok := pub.(*rsa.PublicKey)
	// Reject key-type confusion.
	if !ok {
		// Return a sanitized key mismatch error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "signing key type does not match algorithm"})
	}
	// Hash the signing input with the bound digest.
	digest, err := hashSigningInput(hash, signingInput)
	// Propagate any hash selection error.
	if err != nil {
		// Return the sanitized hash error.
		return err
	}
	// Verify the PKCS#1 v1.5 signature.
	if err := rsa.VerifyPKCS1v15(rsaPub, hash, digest, sig); err != nil {
		// Return a sanitized invalid signature error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid signature"})
	}
	// Return nil when verification succeeds.
	return nil
}

// verifyRSAPSS verifies an RSASSA-PSS signature against an *rsa.PublicKey.
func verifyRSAPSS(pub crypto.PublicKey, hash crypto.Hash, signingInput, sig []byte) error {
	// Require an RSA public key for PS* algorithms.
	rsaPub, ok := pub.(*rsa.PublicKey)
	// Reject key-type confusion.
	if !ok {
		// Return a sanitized key mismatch error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "signing key type does not match algorithm"})
	}
	// Hash the signing input with the bound digest.
	digest, err := hashSigningInput(hash, signingInput)
	// Propagate any hash selection error.
	if err != nil {
		// Return the sanitized hash error.
		return err
	}
	// Require salt length equal to the hash output length per JWS RFC 7518 Section 3.5.
	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash}
	// Verify the PSS signature.
	if err := rsa.VerifyPSS(rsaPub, hash, digest, sig, opts); err != nil {
		// Return a sanitized invalid signature error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid signature"})
	}
	// Return nil when verification succeeds.
	return nil
}

// verifyECDSA verifies a raw R||S ECDSA signature bound to curve and hash.
func verifyECDSA(pub crypto.PublicKey, curve elliptic.Curve, hash crypto.Hash, coordSize int, signingInput, sig []byte) error {
	// Require an ECDSA public key on the exact curve bound to the algorithm.
	ecPub, ok := pub.(*ecdsa.PublicKey)
	// Reject key-type and curve confusion.
	if !ok || ecPub.Curve != curve {
		// Return a sanitized key mismatch error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "signing key type does not match algorithm"})
	}
	// Require the fixed-width IEEE P1363 R||S signature encoding.
	if len(sig) != coordSize*2 {
		// Return a sanitized signature length error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid signature length"})
	}
	// Hash the signing input with the bound digest.
	digest, err := hashSigningInput(hash, signingInput)
	// Propagate any hash selection error.
	if err != nil {
		// Return the sanitized hash error.
		return err
	}
	// Decode the fixed-width R and S integers.
	r := new(big.Int).SetBytes(sig[:coordSize])
	s := new(big.Int).SetBytes(sig[coordSize:])
	// Verify the ECDSA signature.
	if !ecdsa.Verify(ecPub, digest, r, s) {
		// Return a sanitized invalid signature error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid signature"})
	}
	// Return nil when verification succeeds.
	return nil
}

// verifyEdDSA verifies an Ed25519 signature against an ed25519.PublicKey.
func verifyEdDSA(pub crypto.PublicKey, signingInput, sig []byte) error {
	// Require an Ed25519 public key for EdDSA.
	edPub, ok := pub.(ed25519.PublicKey)
	// Reject key-type confusion.
	if !ok {
		// Return a sanitized key mismatch error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "signing key type does not match algorithm"})
	}
	// Verify the Ed25519 signature length and value.
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(edPub, signingInput, sig) {
		// Return a sanitized invalid signature error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "invalid signature"})
	}
	// Return nil when verification succeeds.
	return nil
}

// validateIDTokenClaims validates issuer, subject, audience, authorized party,
// nonce, and timestamp claims against expected values and now with bounded skew.
func validateIDTokenClaims(claims idTokenClaims, issuer, clientID, nonce string, now time.Time) error {
	// Require an exact issuer match.
	if claims.Issuer != issuer {
		// Reject tokens issued by another provider.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "issuer mismatch"})
	}
	// Require a non-empty subject identifier.
	if claims.Subject == "" {
		// Reject tokens without a subject claim.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "missing sub claim"})
	}
	// Require clientID to appear in the aud claim.
	if !slices.Contains(claims.Audience, clientID) {
		// Reject tokens not intended for this client.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "audience mismatch"})
	}
	// Enforce azp when multiple audiences are present or when azp is explicitly included.
	if (len(claims.Audience) > 1 && claims.AZP != clientID) || (claims.AZP != "" && claims.AZP != clientID) {
		// Reject tokens authorized for a different party.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "azp mismatch"})
	}
	// Compare the nonce in constant time to prevent timing side channels.
	if nonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		// Reject tokens missing or mismatching the transaction nonce.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "nonce mismatch"})
	}
	// Require expiration and issued-at timestamps on every ID token.
	if claims.Exp == nil || claims.IAT == nil {
		// Reject tokens missing required timestamp claims.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "missing exp or iat claim"})
	}
	// Convert the current instant to Unix seconds for claim comparisons.
	nowSec := now.Unix()
	// Convert the allowed clock skew to integer seconds.
	skewSec := int64(jwtClockSkew / time.Second)
	// Reject expired tokens beyond the allowed clock skew.
	if nowSec >= int64(*claims.Exp)+skewSec {
		// Return a sanitized expiration error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "token has expired"})
	}
	// Reject tokens issued too far in the future.
	if int64(*claims.IAT) > nowSec+skewSec {
		// Return a sanitized issued-at error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "iat claim is in the future"})
	}
	// Validate the optional not-before claim when present.
	if claims.NBF != nil && nowSec < int64(*claims.NBF)-skewSec {
		// Return a sanitized not-before error.
		return tserr.InvalidFormat(&tserr.InvalidFormatArgs{F: "id_token", Detail: "token is not yet valid"})
	}
	// Indicate that all ID token claims are valid.
	return nil
}
