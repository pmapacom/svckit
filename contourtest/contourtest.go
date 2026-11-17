// Package contourtest drives a service through the LIVE gateway contour over
// real HTTP/Connect in integration tests, including DPoP end-to-end. It lives in
// svckit so every service module can import it (the auth-internal authtest
// package is not importable across modules), and it uses ONLY the standard
// library so svckit stays free of a JOSE dependency.
//
// A DPoP proof is a compact JWS (EdDSA over Ed25519) whose protected header
// carries the public JWK; the gateway's auth verify recomputes the RFC 7638
// thumbprint from that JWK and matches it against the token's cnf.jkt. All of
// that is plain crypto/ed25519 + crypto/sha256 here.
package contourtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

// BaseURL is the gateway address under test (override with CONTOUR_URL).
func BaseURL() string {
	if v := os.Getenv("CONTOUR_URL"); v != "" {
		return v
	}
	return "http://localhost:8088"
}

// RequireContour skips the whole suite unless the gateway answers /healthz, so
// the tests are inert until a contour is actually up.
func RequireContour(t *testing.T) {
	t.Helper()
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(BaseURL() + "/healthz")
	if err != nil {
		t.Skipf("contour not reachable at %s (%v)", BaseURL(), err)
	}
	_ = resp.Body.Close()
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// newJTI returns a fresh random DPoP proof id (the replay key).
func newJTI() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b64(b)
}

// Key is an Ed25519 client key used to sign DPoP proofs.
type Key struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// NewKey returns a fresh Ed25519 DPoP key.
func NewKey() *Key {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Key{priv: priv, pub: pub}
}

// jwk returns the public key as an OKP/Ed25519 JWK.
func (k *Key) jwk() map[string]string {
	return map[string]string{"kty": "OKP", "crv": "Ed25519", "x": b64(k.pub)}
}

// Thumbprint is the RFC 7638 base64url SHA-256 JWK thumbprint (jkt). The member
// set and order (crv, kty, x) are fixed by the RFC, so this matches what the
// server computes from the embedded JWK.
func (k *Key) Thumbprint() string {
	canon := fmt.Sprintf(`{"crv":"Ed25519","kty":"OKP","x":%q}`, b64(k.pub))
	sum := sha256.Sum256([]byte(canon))
	return b64(sum[:])
}

// ATH is base64url(sha256(accessToken)) — the DPoP `ath` access-token binding.
func ATH(access string) string {
	sum := sha256.Sum256([]byte(access))
	return b64(sum[:])
}

// BuildDPoP builds a signed DPoP proof for method+url. ath="" omits the
// access-token binding; jti is the proof id (pass a fixed value for replay
// tests, otherwise a fresh one).
func (k *Key) BuildDPoP(method, url, ath, jti string) string {
	hdr := map[string]any{"typ": "dpop+jwt", "alg": "EdDSA", "jwk": k.jwk()}
	payload := map[string]any{
		"htu": url,
		"htm": method,
		"iat": time.Now().Unix(),
		"jti": jti,
	}
	if ath != "" {
		payload["ath"] = ath
	}
	hb, _ := json.Marshal(hdr)
	pb, _ := json.Marshal(payload)
	signingInput := b64(hb) + "." + b64(pb)
	sig := ed25519.Sign(k.priv, []byte(signingInput))
	return signingInput + "." + b64(sig)
}

// Client drives Connect-over-HTTP RPCs through the gateway with optional DPoP
// and bearer auth. It is NOT safe for concurrent use by multiple goroutines
// while Access/Refresh are being rotated.
type Client struct {
	Base            string
	Key             *Key
	Access, Refresh string
	HTTP            *http.Client
}

// NewClient returns a client bound to a fresh DPoP key and the contour base URL.
func NewClient() *Client {
	return &Client{
		Base: BaseURL(),
		Key:  NewKey(),
		HTTP: &http.Client{Timeout: 10 * time.Second},
	}
}

// Opt tweaks a single request.
type Opt struct {
	Auth    bool              // attach Authorization: DPoP <access> (+ ath binding)
	NoDPoP  bool              // omit the DPoP proof header (public-route tests)
	Proof   string            // override the DPoP proof verbatim (replay tests)
	Headers map[string]string // extra/override headers (spoofing tests)
}

// Post sends a unary Connect JSON request to procedure (e.g.
// "/pmapa.geo.v1.GeoService/ListCountries") and returns the HTTP status and the
// decoded JSON body. A string body is sent verbatim (malformed-JSON tests);
// anything else is JSON-marshalled.
func (c *Client) Post(t *testing.T, procedure string, body any, o Opt) (int, map[string]any) {
	t.Helper()
	url := c.Base + procedure
	var raw []byte
	if s, ok := body.(string); ok {
		raw = []byte(s)
	} else {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatalf("marshal body for %s: %v", procedure, err)
		}
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request for %s: %v", procedure, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")

	if !o.NoDPoP {
		proof := o.Proof
		if proof == "" {
			ath := ""
			if o.Auth {
				ath = ATH(c.Access)
			}
			proof = c.Key.BuildDPoP(http.MethodPost, url, ath, newJTI())
		}
		req.Header.Set("DPoP", proof)
	}
	if o.Auth {
		req.Header.Set("Authorization", "DPoP "+c.Access)
	}
	for k, v := range o.Headers {
		req.Header.Set(k, v)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		t.Fatalf("do %s: %v", procedure, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	return resp.StatusCode, out
}

// ---- auth helpers ----------------------------------------------------------
//
// Every authenticated service sits behind the gateway's auth_request, so a test
// that touches one first needs a DPoP-bound token pair. These helpers drive the
// real auth service (Register/Login) through the same contour and leave the
// client ready to call with Opt{Auth: true}.

const authSvc = "/pmapa.auth.v1.AuthService"

func strValue(v any) string { s, _ := v.(string); return s }

// UniqueEmail returns a collision-free address for a fresh test account.
func UniqueEmail(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%x@example.com", prefix, b)
}

// readTokens pulls the issued pair out of a Register/Login/Refresh response and
// binds it to the client.
func (c *Client) readTokens(t *testing.T, resp map[string]any) {
	t.Helper()
	tokens, ok := resp["tokens"].(map[string]any)
	if !ok {
		t.Fatalf("response carried no token pair: %v", resp)
	}
	c.Access = strValue(tokens["accessToken"])
	c.Refresh = strValue(tokens["refreshToken"])
	if c.Access == "" || c.Refresh == "" {
		t.Fatalf("empty tokens in pair: %v", tokens)
	}
}

// Register creates an account through the gateway (DPoP proof, no bearer yet),
// binds the client's key to the issued tokens, and returns the new user id.
func (c *Client) Register(t *testing.T, email, password, handle string) string {
	t.Helper()
	dev := make([]byte, 8)
	_, _ = rand.Read(dev)
	body := map[string]any{
		"email":    email,
		"password": password,
		"handle":   handle,
		"device":   map[string]any{"deviceId": b64(dev), "label": "integration-test"},
	}
	st, resp := c.Post(t, authSvc+"/Register", body, Opt{})
	if st != http.StatusOK {
		t.Fatalf("Register(%s): got %d, want 200 (body %v)", email, st, resp)
	}
	c.readTokens(t, resp)
	return strValue(resp["userId"])
}

// Login exchanges credentials for a fresh token pair bound to the client's key.
func (c *Client) Login(t *testing.T, email, password string) string {
	t.Helper()
	dev := make([]byte, 8)
	_, _ = rand.Read(dev)
	body := map[string]any{
		"email":    email,
		"password": password,
		"device":   map[string]any{"deviceId": b64(dev), "label": "integration-test"},
	}
	st, resp := c.Post(t, authSvc+"/Login", body, Opt{})
	if st != http.StatusOK {
		t.Fatalf("Login(%s): got %d, want 200 (body %v)", email, st, resp)
	}
	c.readTokens(t, resp)
	return strValue(resp["userId"])
}

// RegisterNew registers a brand-new, uniquely named account in one call and
// returns its user id. prefix seeds both the email and the @handle.
func (c *Client) RegisterNew(t *testing.T, prefix string) string {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	email := fmt.Sprintf("%s-%x@example.com", prefix, b)
	handle := fmt.Sprintf("%s%x", prefix, b)
	return c.Register(t, email, "integration-passw0rd", handle)
}
