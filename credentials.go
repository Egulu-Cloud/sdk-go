// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Credential resolves an authentication token for API calls.
type Credential interface {
	GetToken(ctx context.Context) (string, error)
}

// baseURLBinder is implemented by credentials that need the API's address (a service-account key is exchanged at the API).
type baseURLBinder interface {
	BindBaseURL(baseURL string)
}

// refreshableCredential is implemented by credentials whose token can be replaced by asking again (an exchange, the metadata endpoint).
type refreshableCredential interface {
	Exchanged() bool
	Invalidate()
}

// DefaultEguluCredential resolves access tokens following the brand-free fallback chain (ADR-0206 §4):
//  1. Explicit static token
//  2. PLAT_ACCESS_TOKEN
//  3. PLAT_FEDERATED_TOKEN_FILE
//  4. PLAT_SERVICE_ACCOUNT_KEY: an API key, exchanged once at /v1/auth:exchangeApiKey for a short-lived token that is cached
//     until shortly before it expires. The key is a credential for exchange, never a bearer token (C-106).
//  5. The metadata endpoint, only where there is one (MetadataURL, PLAT_METADATA_URL, or PLAT_ON_PLATFORM_VM=1)
//
// The CLI keeps its sign-in in the operating system's key store, not in a file this SDK could read (C-103).
type DefaultEguluCredential struct {
	Token       string
	MetadataURL string
	// BaseURL is the API the key is exchanged at; NewClient fills it in.
	BaseURL string
	// HTTPClient makes the exchange call; http.DefaultClient when nil.
	HTTPClient *http.Client
	// Now is the clock (tests); time.Now when nil.
	Now func() time.Time

	mu        sync.Mutex
	cached    string
	refreshAt time.Time
}

// NewDefaultEguluCredential creates a credential instance with optional defaults.
func NewDefaultEguluCredential(token ...string) *DefaultEguluCredential {
	t := ""
	if len(token) > 0 {
		t = token[0]
	}
	return &DefaultEguluCredential{
		Token: t,
	}
}

// BindBaseURL tells the credential which API it is for, unless one was set.
func (c *DefaultEguluCredential) BindBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.BaseURL == "" {
		c.BaseURL = baseURL
	}
}

// Exchanged reports whether the current token came from an exchange or the metadata endpoint, so asking again can give a different one.
func (c *DefaultEguluCredential) Exchanged() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cached != ""
}

// Invalidate drops an exchanged or fetched token, so the next call gets a new one (the client calls it on a 401).
func (c *DefaultEguluCredential) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cached = ""
}

func (c *DefaultEguluCredential) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// refreshAtFrom returns when to stop using a token: 60 s (or half of a short lifetime) before it expires.
func refreshAtFrom(now time.Time, expiresIn time.Duration) time.Time {
	if expiresIn <= 0 {
		expiresIn = 10 * time.Minute
	}
	reserve := 60 * time.Second
	if expiresIn/2 < reserve {
		reserve = expiresIn / 2
	}
	return now.Add(expiresIn - reserve)
}

// GetToken resolves the bearer token in priority order. The result of an exchange is cached; concurrent callers share one exchange.
func (c *DefaultEguluCredential) GetToken(ctx context.Context) (string, error) {
	// 1. Explicit static token
	if c.Token != "" {
		return strings.TrimSpace(c.Token), nil
	}

	// 2. PLAT_ACCESS_TOKEN
	if envToken := os.Getenv("PLAT_ACCESS_TOKEN"); strings.TrimSpace(envToken) != "" {
		return strings.TrimSpace(envToken), nil
	}

	// 3. PLAT_FEDERATED_TOKEN_FILE (read each time: the platform rotates the file)
	if fedPath := os.Getenv("PLAT_FEDERATED_TOKEN_FILE"); fedPath != "" {
		if data, err := os.ReadFile(fedPath); err == nil {
			if trimmed := strings.TrimSpace(string(data)); trimmed != "" {
				return trimmed, nil
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != "" && c.now().Before(c.refreshAt) {
		return c.cached, nil
	}

	// 4. PLAT_SERVICE_ACCOUNT_KEY
	if saKey := os.Getenv("PLAT_SERVICE_ACCOUNT_KEY"); strings.TrimSpace(saKey) != "" {
		apiKey, err := apiKeyFrom(saKey)
		if err != nil {
			return "", err
		}
		return c.exchangeAPIKey(ctx, apiKey)
	}

	// 5. Metadata endpoint, only where there is one.
	metadataURL := c.MetadataURL
	if metadataURL == "" {
		metadataURL = os.Getenv("PLAT_METADATA_URL")
	}
	if metadataURL == "" && isTruthy(os.Getenv("PLAT_ON_PLATFORM_VM")) {
		metadataURL = "http://169.254.169.254/metadata/v1/identity/token"
	}
	if metadataURL != "" {
		if tok := c.fromMetadata(ctx, metadataURL); tok != "" {
			return tok, nil
		}
	}

	return "", errors.New("no credentials found (checked PLAT_ACCESS_TOKEN, PLAT_FEDERATED_TOKEN_FILE, PLAT_SERVICE_ACCOUNT_KEY and, on a platform VM, the metadata endpoint); set PLAT_ACCESS_TOKEN, or PLAT_SERVICE_ACCOUNT_KEY to an API key")
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// apiKeyFrom returns the key itself: a bare "egl_..." credential, or a key file's JSON with it in key, apiKey or api_key.
// A private_key or token field is never read: only the API key is exchanged, and nothing else is sent.
func apiKeyFrom(value string) (string, error) {
	text := strings.TrimSpace(value)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return text, nil
	}
	for _, name := range []string{"key", "apiKey", "api_key"} {
		if key, ok := parsed[name].(string); ok && strings.TrimSpace(key) != "" {
			return strings.TrimSpace(key), nil
		}
	}
	return "", errors.New("PLAT_SERVICE_ACCOUNT_KEY is JSON without a key, apiKey or api_key field")
}

func (c *DefaultEguluCredential) exchangeAPIKey(ctx context.Context, apiKey string) (string, error) {
	if c.BaseURL == "" {
		return "", errors.New("a service-account key is exchanged at the API: set BaseURL, or use the credential through NewClient")
	}
	base, err := ValidateBaseURL(c.BaseURL)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{"apiKey": apiKey})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/auth:exchangeApiKey", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := noRedirectClient(c.HTTPClient)
	resp, err := client.Do(req)
	if err != nil {
		// A transport error can name the URL but never the body; the key is not in it.
		return "", fmt.Errorf("exchanging the service-account API key: %w", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("exchanging the service-account API key failed: HTTP %d", resp.StatusCode)
	}
	var answer struct {
		AccessToken string `json:"accessToken"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	if err := json.Unmarshal(payload, &answer); err != nil || answer.AccessToken == "" {
		return "", errors.New("exchanging the service-account API key returned no accessToken")
	}
	c.cached = answer.AccessToken
	c.refreshAt = refreshAtFrom(c.now(), time.Duration(answer.ExpiresIn)*time.Second)
	return c.cached, nil
}

func (c *DefaultEguluCredential) fromMetadata(ctx context.Context, metadataURL string) string {
	validURL, err := ValidateMetadataURL(metadataURL)
	if err != nil {
		return ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, validURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Metadata", "true")
	client := noRedirectClient(c.HTTPClient)
	resp, err := client.Do(req)
	if err != nil || resp == nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	token := strings.TrimSpace(string(bodyBytes))
	expiresIn := 300 * time.Second
	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err == nil {
		token = ""
		for _, key := range []string{"access_token", "token"} {
			if tok, ok := payload[key].(string); ok && tok != "" {
				token = strings.TrimSpace(tok)
				break
			}
		}
		for _, key := range []string{"expires_in", "expiresIn"} {
			if seconds, ok := payload[key].(float64); ok && seconds > 0 {
				expiresIn = time.Duration(seconds) * time.Second
				break
			}
		}
	}
	if token == "" {
		return ""
	}
	c.cached = token
	c.refreshAt = refreshAtFrom(c.now(), expiresIn)
	return token
}
