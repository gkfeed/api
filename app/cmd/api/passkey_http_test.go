package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
	"github.com/go-webauthn/webauthn/webauthn"
	"gkfeed/api/internal/db"
)

const passkeyBodyLimit = 1 << 20

type testPasskey struct {
	key       *ecdsa.PrivateKey
	id        []byte
	publicKey []byte
}

func newTestPasskey(t *testing.T) testPasskey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: key.X.FillBytes(make([]byte, 32)), -3: key.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	return testPasskey{key: key, id: []byte("http-test-passkey"), publicKey: publicKey}
}

func (p testPasskey) store(t *testing.T, database *sql.DB) {
	t.Helper()
	if err := db.NewCredentialRepository(database).AddWebAuthnCredential(t.Context(), 1, webauthn.Credential{ID: p.id, PublicKey: p.publicKey}, "test"); err != nil {
		t.Fatal(err)
	}
}

func passkeyChallenge(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	options := decodeResponse[struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}](t, w, http.StatusOK)
	return options.PublicKey.Challenge
}

func (p testPasskey) assertion(t *testing.T, challenge, origin string) string {
	t.Helper()
	clientData, err := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": challenge, "origin": origin})
	if err != nil {
		t.Fatal(err)
	}
	rpHash := sha256.Sum256([]byte("feed.example"))
	authData := append(rpHash[:], 5, 0, 0, 0, 1) // User present and verified, counter 1.
	clientHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(authData, clientHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, p.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	body, err := json.Marshal(map[string]any{
		"id": encode(p.id), "rawId": encode(p.id), "type": "public-key",
		"response": map[string]string{
			"authenticatorData": encode(authData), "clientDataJSON": encode(clientData),
			"signature": encode(signature), "userHandle": encode(binary.BigEndian.AppendUint64(nil, 1)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func requirePasskeyStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d: %s", w.Code, want, w.Body.String())
	}
}

func TestV1PasskeyLogin(t *testing.T) {
	database, cfg := browserFixture(t)
	handler := newHandler(cfg, database)
	begin := func() string {
		return passkeyChallenge(t, browserRequest(handler, "POST", "/api/v1/auth/login/begin", "", "", nil))
	}
	finish := func(body string) *httptest.ResponseRecorder {
		return browserRequest(handler, "POST", "/api/v1/auth/login/finish", body, "", nil)
	}
	p := newTestPasskey(t)

	requirePasskeyStatus(t, finish(p.assertion(t, begin(), browserOrigin)), http.StatusUnauthorized) // Unknown credential.
	p.store(t, database)
	requirePasskeyStatus(t, finish(p.assertion(t, begin(), "https://wrong.example")), http.StatusUnauthorized)
	requirePasskeyStatus(t, finish("{"), http.StatusBadRequest)

	body := p.assertion(t, begin(), browserOrigin)
	padded := body + strings.Repeat(" ", passkeyBodyLimit-len(body))
	requirePasskeyStatus(t, finish(padded+" "), http.StatusBadRequest)
	// Rejecting an oversized request must leave the challenge available for a retry.
	w := finish(padded)
	result := decodeResponse[struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		CredentialID string `json:"credential_id"`
	}](t, w, http.StatusOK)
	if result.AccessToken == "" || result.RefreshToken == "" || result.CredentialID != base64.RawURLEncoding.EncodeToString(p.id) {
		t.Fatal("v1 passkey response must contain both tokens and the credential ID")
	}
	if w.Header().Get("Cache-Control") != "no-store" || len(w.Result().Cookies()) != 0 {
		t.Fatal("v1 passkey login must be non-cacheable and return tokens only")
	}
	requirePasskeyStatus(t, finish(body), http.StatusUnauthorized)
}

func TestPasskeyRegistration(t *testing.T) {
	database, cfg := browserFixture(t)
	handler := newHandler(cfg, database)
	cookie := browserLogin(t, handler)
	begin := func(body string) *httptest.ResponseRecorder {
		return browserRequest(handler, "POST", "/api/v1/auth/register/begin", body, browserOrigin, cookie)
	}
	finish := func(body string) *httptest.ResponseRecorder {
		return browserRequest(handler, "POST", "/api/v1/auth/register/finish", body, browserOrigin, cookie)
	}

	for name, body := range map[string]string{
		"malformed":   `{"name":`,
		"extra value": `{} {}`,
		"oversized":   `{}` + strings.Repeat(" ", passkeyBodyLimit),
	} {
		t.Run(name, func(t *testing.T) {
			requirePasskeyStatus(t, begin(body), http.StatusBadRequest)
		})
	}
	requirePasskeyStatus(t, begin(""), http.StatusOK)
	requirePasskeyStatus(t, finish("{"), http.StatusBadRequest)

	challenge := passkeyChallenge(t, begin(`{"name":"laptop"}`))
	p := newTestPasskey(t)
	rpHash := sha256.Sum256([]byte(cfg.WebAuthnRPID))
	authData := append(rpHash[:], 0x45, 0, 0, 0, 1)  // Present, verified, attested credential data.
	authData = append(authData, make([]byte, 16)...) // AAGUID.
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(p.id)))
	authData = append(authData, p.id...)
	authData = append(authData, p.publicKey...)
	attestation, err := cbor.Marshal(map[string]any{"fmt": "none", "authData": authData, "attStmt": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	clientData, err := json.Marshal(map[string]string{"type": "webauthn.create", "challenge": challenge, "origin": browserOrigin})
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	body, err := json.Marshal(map[string]any{
		"id": encode(p.id), "rawId": encode(p.id), "type": "public-key",
		"response": map[string]string{"clientDataJSON": encode(clientData), "attestationObject": encode(attestation)},
	})
	if err != nil {
		t.Fatal(err)
	}

	requirePasskeyStatus(t, finish(string(body)+strings.Repeat(" ", passkeyBodyLimit)), http.StatusBadRequest)
	result := decodeResponse[map[string]string](t, finish(string(body)), http.StatusOK)
	if result["id"] != encode(p.id) || result["name"] != "laptop" {
		t.Fatalf("unexpected registration response: %v", result)
	}
	requirePasskeyStatus(t, finish(string(body)), http.StatusBadRequest)
}
