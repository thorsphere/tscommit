// Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
//
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
// found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

package oidc_test

// Import packages
import (
	"crypto"          // Import the crypto package for hash algorithm identifiers.
	"crypto/ecdsa"    // Import the crypto/ecdsa package for signing ECDSA test tokens.
	"crypto/ed25519"  // Import the crypto/ed25519 package for signing EdDSA test tokens.
	"crypto/elliptic" // Import the crypto/elliptic package for curve generation.
	"crypto/rand"     // Import the crypto/rand package for generating test keys and signatures.
	"crypto/rsa"      // Import the crypto/rsa package for signing RSA test tokens.
	"crypto/sha256"   // Import the crypto/sha256 package for SHA-256 digests.
	"crypto/sha512"   // Import the crypto/sha512 package for SHA-384 and SHA-512 digests.
	"encoding/base64" // Import the encoding/base64 package for compact JWT encoding.
	"encoding/json"   // Import the encoding/json package for marshaling JWT segments.
	"testing"         // Import the testing package for unit tests.
	"time"            // Import the time package for claim timestamp checks.

	"github.com/thorsphere/tscommit/internal/oidc" // Import the oidc package under test.
	"github.com/thorsphere/tserr"                  // Import the tserr package for assertions.
)

// signJWT builds a compact JWS signed with the given algorithm and private key.
func signJWT(t *testing.T, alg, kid string, claims map[string]any, priv any) string {
	// Mark as a test helper.
	t.Helper()
	// Marshal the JWS header.
	hdrRaw, err := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	// Stop on marshal failure.
	if err != nil {
		// Report header marshal failure.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "json.Marshal header", Err: err}))
	}
	// Marshal the JWT claims payload.
	payloadRaw, err := json.Marshal(claims)
	// Stop on marshal failure.
	if err != nil {
		// Report claims marshal failure.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "json.Marshal claims", Err: err}))
	}
	// Build the unsigned compact JWS signing input.
	enc := base64.RawURLEncoding.EncodeToString
	signingInput := enc(hdrRaw) + "." + enc(payloadRaw)
	// Compute the requested signature algorithm.
	var sig []byte
	switch alg {
	case "none":
		// Leave signature empty for alg:none tests.
		return signingInput + ".eA"
	case "RS256":
		sum := sha256.Sum256([]byte(signingInput))
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	case "RS384":
		sum := sha512.Sum384([]byte(signingInput))
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA384, sum[:])
	case "RS512":
		sum := sha512.Sum512([]byte(signingInput))
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA512, sum[:])
	case "PS256":
		sum := sha256.Sum256([]byte(signingInput))
		sig, err = rsa.SignPSS(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256})
	case "PS384":
		sum := sha512.Sum384([]byte(signingInput))
		sig, err = rsa.SignPSS(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA384, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA384})
	case "PS512":
		sum := sha512.Sum512([]byte(signingInput))
		sig, err = rsa.SignPSS(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA512, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA512})
	case "ES256":
		sum := sha256.Sum256([]byte(signingInput))
		sig = signECDSAP1363(t, priv.(*ecdsa.PrivateKey), sum[:], 32)
	case "ES384":
		sum := sha512.Sum384([]byte(signingInput))
		sig = signECDSAP1363(t, priv.(*ecdsa.PrivateKey), sum[:], 48)
	case "ES512":
		sum := sha512.Sum512([]byte(signingInput))
		sig = signECDSAP1363(t, priv.(*ecdsa.PrivateKey), sum[:], 66)
	case "EdDSA":
		sig = ed25519.Sign(priv.(ed25519.PrivateKey), []byte(signingInput))
	default:
		// Fail fast on unsupported test algorithm names.
		t.Fatalf("unsupported test alg %q", alg)
	}
	// Stop on signing error.
	if err != nil {
		// Report signing failure.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "signJWT", Err: err}))
	}
	// Return the compact JWS string.
	return signingInput + "." + enc(sig)
}

// signECDSAP1363 signs digest and formats the ECDSA signature as fixed-width R||S.
func signECDSAP1363(t *testing.T, priv *ecdsa.PrivateKey, digest []byte, coordSize int) []byte {
	// Mark as a test helper.
	t.Helper()
	// Sign the digest.
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest)
	// Stop on signing failure.
	if err != nil {
		// Report ECDSA signing error.
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.Sign", Err: err}))
	}
	// Pad R and S to fixed width.
	out := make([]byte, coordSize*2)
	r.FillBytes(out[:coordSize])
	s.FillBytes(out[coordSize:])
	// Return the IEEE P1363 signature bytes.
	return out
}

// baseClaims returns valid OpenID Connect claims relative to now.
func baseClaims(issuer, clientID, nonce string, now time.Time) map[string]any {
	// Return a fresh map so tests can mutate individual claims safely.
	return map[string]any{
		"iss":   issuer,
		"sub":   "user-123",
		"aud":   clientID,
		"nonce": nonce,
		"iat":   now.Add(-10 * time.Second).Unix(),
		"nbf":   now.Add(-10 * time.Second).Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
	}
}

// TestVerifyIDTokenAlgorithms verifies all supported RSA, PSS, ECDSA, and EdDSA algorithms.
func TestVerifyIDTokenAlgorithms(t *testing.T) {
	// Fixed reference values for verification.
	const (
		issuer   = "https://id.example.test"
		clientID = "tscommit-web"
		nonce    = "nonce-value-123"
	)
	now := time.Unix(1700000000, 0)
	// Generate one key per family/curve.
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "rsa.GenerateKey", Err: err}))
	}
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P256)", Err: err}))
	}
	p384Priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P384)", Err: err}))
	}
	p521Priv, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey(P521)", Err: err}))
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ed25519.GenerateKey", Err: err}))
	}
	// Define algorithm test matrix.
	cases := []struct {
		alg  string          // The JWS signing algorithm.
		priv any             // The signing private key.
		pub  oidc.TestJWKKey // The verifying JWK key.
	}{
		{alg: "RS256", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey, Alg: "RS256"}},
		{alg: "RS384", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey}},
		{alg: "RS512", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey}},
		{alg: "PS256", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey}},
		{alg: "PS384", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey}},
		{alg: "PS512", priv: rsaPriv, pub: oidc.TestJWKKey{Pub: &rsaPriv.PublicKey}},
		{alg: "ES256", priv: p256Priv, pub: oidc.TestJWKKey{Pub: &p256Priv.PublicKey}},
		{alg: "ES384", priv: p384Priv, pub: oidc.TestJWKKey{Pub: &p384Priv.PublicKey}},
		{alg: "ES512", priv: p521Priv, pub: oidc.TestJWKKey{Pub: &p521Priv.PublicKey}},
		{alg: "EdDSA", priv: edPriv, pub: oidc.TestJWKKey{Pub: edPub}},
	}
	// Verify every supported algorithm succeeds and returns the subject claim.
	for _, tc := range cases {
		// Run each algorithm in its own subtest.
		t.Run(tc.alg, func(t *testing.T) {
			token := signJWT(t, tc.alg, "kid-1", baseClaims(issuer, clientID, nonce, now), tc.priv)
			sub, err := oidc.VerifyIDToken(token, tc.pub, issuer, clientID, nonce, now)
			if err != nil {
				t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "VerifyIDToken", Err: err}))
			}
			if sub != "user-123" {
				t.Error(tserr.EqualStr(&tserr.EqualStrArgs{Var: "sub", Actual: sub, Want: "user-123"}))
			}
		})
	}
}

// TestVerifyIDTokenNegative verifies rejection of alg:none, key confusion, bad
// signatures, and invalid OIDC claims.
func TestVerifyIDTokenNegative(t *testing.T) {
	// Fixed reference values for verification.
	const (
		issuer   = "https://id.example.test"
		clientID = "tscommit-web"
		nonce    = "nonce-value-123"
	)
	now := time.Unix(1700000000, 0)
	// Generate test keys.
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ed25519.GenerateKey", Err: err}))
	}
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "ecdsa.GenerateKey", Err: err}))
	}
	key := oidc.TestJWKKey{Pub: edPub}
	// Helper to clone and mutate claims.
	mutate := func(fn func(map[string]any)) map[string]any {
		c := baseClaims(issuer, clientID, nonce, now)
		fn(c)
		return c
	}
	// Define positive multi-audience case separately first.
	multiAud := mutate(func(c map[string]any) {
		c["aud"] = []string{"other-client", clientID}
		c["azp"] = clientID
	})
	if _, err := oidc.VerifyIDToken(signJWT(t, "EdDSA", "k1", multiAud, edPriv), key, issuer, clientID, nonce, now); err != nil {
		t.Fatal(tserr.NilExpected(&tserr.NilExpectedArgs{Op: "VerifyIDToken multi-aud", Err: err}))
	}
	// Define negative token and claim cases.
	cases := []struct {
		name  string          // The scenario name.
		token string          // The compact JWT string to verify.
		pub   oidc.TestJWKKey // The JWK passed to VerifyIDToken.
		nonce string          // The expected nonce.
	}{
		{name: "not three parts", token: "a.b", pub: key, nonce: nonce},
		{name: "alg none", token: signJWT(t, "none", "k1", baseClaims(issuer, clientID, nonce, now), nil), pub: key, nonce: nonce},
		{name: "missing kid", token: signJWT(t, "EdDSA", "", baseClaims(issuer, clientID, nonce, now), edPriv), pub: key, nonce: nonce},
		{name: "JWK alg mismatch", token: signJWT(t, "EdDSA", "k1", baseClaims(issuer, clientID, nonce, now), edPriv), pub: oidc.TestJWKKey{Pub: edPub, Alg: "RS256"}, nonce: nonce},
		{name: "key type confusion", token: signJWT(t, "ES256", "k1", baseClaims(issuer, clientID, nonce, now), p256Priv), pub: key, nonce: nonce},
		{name: "issuer mismatch", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["iss"] = "https://evil.test" }), edPriv), pub: key, nonce: nonce},
		{name: "empty sub", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["sub"] = "" }), edPriv), pub: key, nonce: nonce},
		{name: "aud mismatch", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["aud"] = "other" }), edPriv), pub: key, nonce: nonce},
		{name: "multi aud missing azp", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["aud"] = []string{"other", clientID} }), edPriv), pub: key, nonce: nonce},
		{name: "azp mismatch", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["azp"] = "other" }), edPriv), pub: key, nonce: nonce},
		{name: "nonce mismatch", token: signJWT(t, "EdDSA", "k1", baseClaims(issuer, clientID, "wrong", now), edPriv), pub: key, nonce: nonce},
		{name: "empty expected nonce", token: signJWT(t, "EdDSA", "k1", baseClaims(issuer, clientID, nonce, now), edPriv), pub: key, nonce: ""},
		{name: "missing exp", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { delete(c, "exp") }), edPriv), pub: key, nonce: nonce},
		{name: "missing iat", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { delete(c, "iat") }), edPriv), pub: key, nonce: nonce},
		{name: "expired token", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["exp"] = now.Add(-61 * time.Second).Unix() }), edPriv), pub: key, nonce: nonce},
		{name: "future iat", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["iat"] = now.Add(61 * time.Second).Unix() }), edPriv), pub: key, nonce: nonce},
		{name: "future nbf", token: signJWT(t, "EdDSA", "k1", mutate(func(c map[string]any) { c["nbf"] = now.Add(61 * time.Second).Unix() }), edPriv), pub: key, nonce: nonce},
	}
	// Run every negative case and require rejection.
	for _, tc := range cases {
		// Run in its own subtest.
		t.Run(tc.name, func(t *testing.T) {
			if _, err := oidc.VerifyIDToken(tc.token, tc.pub, issuer, clientID, tc.nonce, now); err == nil {
				t.Fatal(tserr.NilFailed("VerifyIDToken"))
			}
		})
	}
}
