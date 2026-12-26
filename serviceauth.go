package svckit

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
)

const serviceTokenHeader = "X-PMapa-Service-Token"

type serviceAuth struct {
	required bool
	keys     map[string][sha256.Size]byte
	token    string
}

// loadServiceAuth accepts hashes of independent, high-entropy bearer tokens.
// A receiver never needs the private token of another service.
func loadServiceAuth(target string) (*serviceAuth, error) {
	a := &serviceAuth{required: os.Getenv("PMAPA_SERVICE_AUTH") == "required", keys: make(map[string][sha256.Size]byte), token: os.Getenv("PMAPA_SERVICE_TOKEN")}
	mode := os.Getenv("PMAPA_SERVICE_AUTH")
	if mode != "" && mode != "required" {
		return nil, fmt.Errorf("invalid PMAPA_SERVICE_AUTH")
	}
	if !a.required {
		return a, nil
	}
	for _, entry := range strings.Split(os.Getenv("PMAPA_SERVICE_KEYS"), ",") {
		name, value, ok := strings.Cut(strings.TrimSpace(entry), "=")
		raw, err := hex.DecodeString(value)
		if !ok || name == "" || err != nil || len(raw) != sha256.Size {
			return nil, fmt.Errorf("invalid PMAPA_SERVICE_KEYS entry")
		}
		caller, audience, ok := strings.Cut(name, "@")
		if !ok || caller == "" || audience == "" {
			return nil, fmt.Errorf("invalid service audience")
		}
		if audience != target {
			continue
		}
		name = caller
		if _, exists := a.keys[name]; exists {
			return nil, fmt.Errorf("duplicate service identity %q", name)
		}
		var digest [sha256.Size]byte
		copy(digest[:], raw)
		a.keys[name] = digest
	}
	if a.identity(deriveServiceToken(a.token, target)) != target {
		return nil, fmt.Errorf("PMAPA_SERVICE_TOKEN is missing or not registered")
	}
	return a, nil
}

// Each caller derives a separate credential for each destination. A service
// receiving one credential cannot use it to impersonate the caller elsewhere.
func deriveServiceToken(master, target string) string {
	if master == "" || target == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(master))
	_, _ = mac.Write([]byte("pmapa-service-v1:" + target))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *serviceAuth) identity(token string) string {
	if token == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	for name, expected := range a.keys {
		if subtle.ConstantTimeCompare(digest[:], expected[:]) == 1 {
			return name
		}
	}
	return ""
}

// serviceAllowed limits a service credential to its actual outbound calls.
// Gateway requests have already passed user authentication at the edge.
func serviceAllowed(name, path string) bool {
	if path == "/internal/logz" || path == "/internal/stats" {
		return name == "telegrambot"
	}
	if name == "gateway" {
		return strings.HasPrefix(path, "/pmapa.") && !strings.HasPrefix(path, "/pmapa.api.")
	}
	if path == "/pmapa.api.purge.PurgeService/PurgeUser" ||
		path == "/pmapa.api.email.EmailService/SendEmail" ||
		path == "/pmapa.user.v1.UserService/UpdateMyProfile" {
		return name == "auth"
	}
	if path == "/pmapa.api.notify.NotifyService/Notify" {
		return name == "post" || name == "message" || name == "user"
	}
	if path == "/pmapa.user.v1.UserService/GetProfile" {
		return name == "post" || name == "message"
	}
	if path == "/pmapa.user.v1.UserService/BatchGetProfiles" || path == "/pmapa.user.v1.UserService/ListFollowing" {
		return name == "post"
	}
	if path == "/pmapa.api.stats.StatsService/Inc" || path == "/pmapa.api.stats.StatsService/Set" {
		switch name {
		case "user", "post", "message", "travel", "store", "stay", "media":
			return true
		}
	}
	return false
}

func (a *serviceAuth) wrap(next http.Handler) http.Handler {
	if !a.required {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protected := strings.HasPrefix(r.URL.Path, "/pmapa.") || r.URL.Path == "/internal/logz" || r.URL.Path == "/internal/stats"
		if !protected {
			next.ServeHTTP(w, r)
			return
		}
		name := a.identity(r.Header.Get(serviceTokenHeader))
		if name == "" {
			http.Error(w, "service authentication required", http.StatusUnauthorized)
			return
		}
		if !serviceAllowed(name, r.URL.Path) {
			http.Error(w, "service access denied", http.StatusForbidden)
			return
		}
		r.Header.Del(serviceTokenHeader)
		next.ServeHTTP(w, r)
	})
}

// The standard HTTP clients used by Connect share DefaultTransport. In required
// mode attach credentials only to RPC requests for explicitly trusted hosts.
// Other HTTP traffic, including object storage and OIDC, is left untouched.
type serviceTransport struct {
	base  http.RoundTripper
	token string
	hosts map[string]string
}

func (t *serviceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if target := t.hosts[strings.ToLower(req.URL.Host)]; target != "" && strings.HasPrefix(req.URL.Path, "/pmapa.") {
		clone := req.Clone(req.Context())
		clone.Header.Set(serviceTokenHeader, deriveServiceToken(t.token, target))
		return t.base.RoundTrip(clone)
	}
	return t.base.RoundTrip(req)
}

func init() {
	if os.Getenv("PMAPA_SERVICE_AUTH") != "required" {
		return
	}
	hosts := os.Getenv("PMAPA_SERVICE_HOSTS")
	if hosts == "" {
		hosts = "auth=auth:8080,user=user:8080,post=post:8080,message=message:8080,travel=travel:8080,media=media:8080,notification=notification:8080,stats=stats:8080,store=store:8080,stay=stay:8080,geo=geo:8080"
	}
	allowed := make(map[string]string)
	for _, entry := range strings.Split(hosts, ",") {
		name, host, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if ok && name != "" && host != "" {
			allowed[strings.ToLower(host)] = name
		}
	}
	http.DefaultTransport = &serviceTransport{base: http.DefaultTransport, token: os.Getenv("PMAPA_SERVICE_TOKEN"), hosts: allowed}
}

// Keep the standard transport's connection pooling and timeouts for RPCs.
var _ http.RoundTripper = (*serviceTransport)(nil)
