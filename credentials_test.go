// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// C-106: a service-account API key is exchanged once for a short-lived token; the key itself is never a bearer token.

const testKey = "egl_0123456789abcdef_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq_12345678"

type seenRequest struct {
	path          string
	authorization string
	body          string
}

type exchangeServer struct {
	*httptest.Server
	mu        sync.Mutex
	seen      []seenRequest
	exchanges int
	// rejectFirst makes the API answer 401 to the first exchanged token.
	rejectFirst bool
}

func newExchangeServer(t *testing.T) *exchangeServer {
	t.Helper()
	s := &exchangeServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.seen = append(s.seen, seenRequest{r.URL.Path, r.Header.Get("Authorization"), string(body)})
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/auth:exchangeApiKey" {
			s.mu.Lock()
			s.exchanges++
			n := s.exchanges
			s.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": fmt.Sprintf("short-%d", n), "expiresIn": 600})
			return
		}
		if s.rejectFirst && r.Header.Get("Authorization") == "Bearer short-1" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "unauthenticated", "title": "Unauthenticated", "status": 401})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{}})
	}))
	t.Cleanup(s.Close)
	return s
}

func clearCredentialEnv(t *testing.T) {
	t.Helper()
	for _, n := range []string{"PLAT_ACCESS_TOKEN", "PLAT_FEDERATED_TOKEN_FILE", "PLAT_SERVICE_ACCOUNT_KEY", "PLAT_METADATA_URL", "PLAT_ON_PLATFORM_VM"} {
		t.Setenv(n, "")
	}
}

func (s *exchangeServer) apiAuthorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.seen {
		if r.path == "/v1/jwks" {
			out = append(out, r.authorization)
		}
	}
	return out
}

func TestAPIKeyIsExchangedOnceAndOnlyTheShortLivedTokenReachesTheAPI(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("PLAT_SERVICE_ACCOUNT_KEY", testKey)
	s := newExchangeServer(t)
	client := NewClient(WithBaseURL(s.URL))
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest(http.MethodGet, s.URL+"/v1/jwks", nil)
		if _, err := client.Do(req, nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if s.exchanges != 1 {
		t.Fatalf("want one exchange, got %d", s.exchanges)
	}
	got := s.apiAuthorizations()
	if len(got) != 2 || got[0] != "Bearer short-1" || got[1] != "Bearer short-1" {
		t.Fatalf("want the exchanged token twice, got %v", got)
	}
	for _, r := range s.seen {
		if r.path != "/v1/auth:exchangeApiKey" && (strings.Contains(r.authorization, testKey) || strings.Contains(r.body, testKey)) {
			t.Fatalf("the key reached %s", r.path)
		}
		if r.path == "/v1/auth:exchangeApiKey" && (r.authorization != "" || !strings.Contains(r.body, testKey)) {
			t.Fatalf("the exchange carries the key in its body and no bearer: %+v", r)
		}
	}
}

func TestKeyFileSendsItsKeyAndNeverItsPrivateKey(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("PLAT_SERVICE_ACCOUNT_KEY", `{"key":"`+testKey+`","private_key":"-----BEGIN PRIVATE KEY-----SECRET-PRIVATE","token":"not-a-bearer"}`)
	s := newExchangeServer(t)
	client := NewClient(WithBaseURL(s.URL))
	req, _ := http.NewRequest(http.MethodGet, s.URL+"/v1/jwks", nil)
	if _, err := client.Do(req, nil); err != nil {
		t.Fatal(err)
	}
	all := fmt.Sprint(s.seen)
	if strings.Contains(all, "SECRET-PRIVATE") || strings.Contains(all, "not-a-bearer") {
		t.Fatalf("a private key or token field was sent: %s", all)
	}
	if !strings.Contains(all, testKey) {
		t.Fatal("the key itself was not exchanged")
	}
}

func TestTokenIsExchangedAgainShortlyBeforeItExpires(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("PLAT_SERVICE_ACCOUNT_KEY", testKey)
	s := newExchangeServer(t)
	now := time.Unix(1_000_000, 0)
	cred := &DefaultEguluCredential{BaseURL: s.URL, Now: func() time.Time { return now }}
	ctx := context.Background()
	if tok, err := cred.GetToken(ctx); err != nil || tok != "short-1" {
		t.Fatalf("first: %q %v", tok, err)
	}
	now = now.Add(539 * time.Second) // 61 s left of 600
	if tok, _ := cred.GetToken(ctx); tok != "short-1" {
		t.Fatalf("still cached, got %q", tok)
	}
	now = now.Add(2 * time.Second) // under 60 s left
	if tok, _ := cred.GetToken(ctx); tok != "short-2" {
		t.Fatalf("exchanged again, got %q", tok)
	}
}

func TestA401OnAnExchangedTokenExchangesAgainOnceAndRepeatsTheCall(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("PLAT_SERVICE_ACCOUNT_KEY", testKey)
	s := newExchangeServer(t)
	s.rejectFirst = true
	client := NewClient(WithBaseURL(s.URL))
	req, _ := http.NewRequest(http.MethodGet, s.URL+"/v1/jwks", nil)
	if _, err := client.Do(req, nil, WithCustomRetry(0, time.Millisecond, func(time.Duration) {})); err != nil {
		t.Fatal(err)
	}
	got := s.apiAuthorizations()
	if len(got) != 2 || got[0] != "Bearer short-1" || got[1] != "Bearer short-2" || s.exchanges != 2 {
		t.Fatalf("want one replay with a new token, got %v after %d exchanges", got, s.exchanges)
	}
}

func TestRefusedExchangeIsAnErrorThatNeverPrintsTheKeyAndTheCallIsNotSent(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("PLAT_SERVICE_ACCOUNT_KEY", testKey)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	client := NewClient(WithBaseURL(server.URL))
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/v1/jwks", nil)
	_, err := client.Do(req, nil)
	if err == nil || strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("want an error naming HTTP 401 and not the key, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("only the exchange may be sent, got %d calls", calls)
	}
}

func TestMetadataEndpointIsNotProbedUnlessSomethingSaysThereIsOne(t *testing.T) {
	clearCredentialEnv(t)
	cred := &DefaultEguluCredential{HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("the metadata endpoint was probed")
		return nil, nil
	})}}
	if _, err := cred.GetToken(context.Background()); err == nil {
		t.Fatal("want a no-credentials error")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
