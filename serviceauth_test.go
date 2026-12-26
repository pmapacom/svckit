package svckit

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceAuthentication(t *testing.T) {
	tokens := map[string]string{"gateway": "edge-secret", "auth": "auth-secret", "post": "post-secret", "telegrambot": "bot-secret", "user": "user-secret"}
	var keys []string
	for name, token := range tokens {
		digest := sha256.Sum256([]byte(deriveServiceToken(token, "user")))
		keys = append(keys, name+"@user="+hex.EncodeToString(digest[:]))
	}
	t.Setenv("PMAPA_SERVICE_AUTH", "required")
	t.Setenv("PMAPA_SERVICE_KEYS", strings.Join(keys, ","))
	t.Setenv("PMAPA_SERVICE_TOKEN", tokens["user"])
	a, err := loadServiceAuth("user")
	if err != nil {
		t.Fatal(err)
	}
	handler := a.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	cases := []struct {
		path, token string
		status      int
	}{
		{"/pmapa.user.v1.UserService/GetProfile", "", 401},
		{"/pmapa.user.v1.UserService/GetProfile", "wrong", 401},
		{"/pmapa.user.v1.UserService/GetProfile", tokens["post"], 204},
		{"/pmapa.api.purge.PurgeService/PurgeUser", tokens["post"], 403},
		{"/pmapa.api.purge.PurgeService/PurgeUser", tokens["auth"], 204},
		{"/pmapa.api.purge.PurgeService/PurgeUser", tokens["gateway"], 403},
		{"/pmapa.user.v1.UserService/Follow", tokens["gateway"], 204},
		{"/internal/logz", tokens["gateway"], 403},
		{"/internal/logz", tokens["telegrambot"], 204},
		{"/readyz", "", 204},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		token := tc.token
		for _, master := range tokens {
			if token == master {
				token = deriveServiceToken(master, "user")
				break
			}
		}
		req.Header.Set(serviceTokenHeader, token)
		req.Header.Set("X-User-Id", "forged")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s token=%q: got %d want %d", tc.path, tc.token, w.Code, tc.status)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/pmapa.user.v1.UserService/GetProfile", nil)
	req.Header.Set(serviceTokenHeader, deriveServiceToken(tokens["post"], "message"))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("cross-target token accepted: %d", w.Code)
	}
	t.Setenv("PMAPA_SERVICE_TOKEN", "unregistered")
	if _, err := loadServiceAuth("user"); err == nil {
		t.Fatal("unregistered token accepted")
	}
}

type captureTransport struct{ req *http.Request }

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.req = r
	return &http.Response{StatusCode: 200, Body: http.NoBody, Header: make(http.Header)}, nil
}

func TestServiceTransportOnlySendsToAllowedRPCHosts(t *testing.T) {
	base := &captureTransport{}
	tr := &serviceTransport{base: base, token: "secret", hosts: map[string]string{"user:8080": "user"}}
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"http://user:8080/pmapa.user.v1.UserService/GetProfile", true},
		{"http://user:8080/internal/stats", false},
		{"https://example.com/pmapa.user.v1.UserService/GetProfile", false},
		{"http://user.evil:8080/pmapa.user.v1.UserService/GetProfile", false},
	} {
		req, _ := http.NewRequest(http.MethodPost, tc.url, nil)
		if _, err := tr.RoundTrip(req); err != nil {
			t.Fatal(err)
		}
		if got := base.req.Header.Get(serviceTokenHeader) != ""; got != tc.want {
			t.Errorf("%s: token present=%v", tc.url, got)
		}
		if tc.want && base.req.Header.Get(serviceTokenHeader) != deriveServiceToken("secret", "user") {
			t.Fatal("incorrect destination credential")
		}
		if req.Header.Get(serviceTokenHeader) != "" {
			t.Fatal("original request mutated")
		}
	}
}
