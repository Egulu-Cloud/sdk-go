// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Operation represents an AIP-151 long-running operation (ADR-0102).
type Operation struct {
	Name     string        `json:"name"`
	Done     bool          `json:"done"`
	Response any           `json:"response,omitempty"`
	Error    *ProblemError `json:"error,omitempty"`
}

// Plan represents an ADR-0102 plan resource.
type Plan struct {
	Name       string `json:"name"`
	Digest     string `json:"digest,omitempty"`
	State      string `json:"state,omitempty"`
	ExpireTime string `json:"expireTime,omitempty"`
}

// ApplyPlanRequest represents the request body for plan apply.
type ApplyPlanRequest struct {
	Digest string `json:"digest,omitempty"`
}

// Client is the primary Egulu Cloud API client.
type Client struct {
	BaseURL    string
	Credential Credential
	HTTPClient *http.Client
	Timeout    time.Duration
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithBaseURL overrides the default API endpoint.
func WithBaseURL(u string) ClientOption {
	return func(c *Client) { c.BaseURL = strings.TrimRight(u, "/") }
}

// WithCredential sets custom credentials.
func WithCredential(cred Credential) ClientOption {
	return func(c *Client) { c.Credential = cred }
}

// WithHTTPClient sets the underlying HTTP client.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) { c.HTTPClient = httpClient }
}

// NewClient constructs an Egulu Client.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		BaseURL:    "https://api.egulu.cloud",
		Credential: NewDefaultEguluCredential(),
		HTTPClient: http.DefaultClient,
		Timeout:    30 * time.Second,
	}
	for _, opt := range opts {
		opt(c)
	}
	// A credential that exchanges a key needs to know which API it is for (C-106).
	if binder, ok := c.Credential.(baseURLBinder); ok {
		binder.BindBaseURL(c.BaseURL)
	}
	return c
}

// RequestOption configures individual requests.
type RequestOption func(*requestOptions)

type requestOptions struct {
	validateOnly bool
	requestID    string
	maxRetries   int
	retryDelay   time.Duration // base of the capped exponential backoff
	sleeper      func(time.Duration)
	jitter       func(time.Duration) time.Duration
	headers      map[string]string
	generatedID  bool // requestID was made up by the SDK, not given by the caller
	repeatSafe   bool // the contract lets this call carry a requestId, or it is a read (set by Execute and Wait)
}

// WithValidateOnly adds ?validateOnly=true to the request.
func WithValidateOnly() RequestOption {
	return func(o *requestOptions) { o.validateOnly = true }
}

// WithRequestID sets an explicit idempotency requestId. A mutation with an explicit requestId is safe to repeat.
func WithRequestID(reqID string) RequestOption {
	return func(o *requestOptions) { o.requestID = reqID }
}

// WithIfMatch sends the precondition as the If-Match header, the one transport the server honours (C-155).
func WithIfMatch(etag string) RequestOption {
	return func(o *requestOptions) { o.headers["If-Match"] = etag }
}

// WithCustomRetry configures retries: the number of retries, the base of the backoff, and the sleep function
// (nil sleeps until the context is done).
func WithCustomRetry(maxRetries int, delay time.Duration, sleeper func(time.Duration)) RequestOption {
	return func(o *requestOptions) {
		o.maxRetries = maxRetries
		o.retryDelay = delay
		o.sleeper = sleeper
	}
}

// WithJitter replaces the random source of the backoff: it maps a ceiling to a delay in [0, ceiling). For tests.
func WithJitter(jitter func(time.Duration) time.Duration) RequestOption {
	return func(o *requestOptions) { o.jitter = jitter }
}

func withRepeatSafe(safe bool) RequestOption {
	return func(o *requestOptions) { o.repeatSafe = safe }
}

// withGeneratedRequestID carries a requestId the SDK made up: it deduplicates on a server that honours it, but does not
// by itself make a repeat safe.
func withGeneratedRequestID(id string) RequestOption {
	return func(o *requestOptions) {
		o.requestID = id
		o.generatedID = true
	}
}

func withHeader(name, value string) RequestOption {
	return func(o *requestOptions) { o.headers[name] = value }
}

func randomRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("req-%s", hex.EncodeToString(b))
}

// Post sends a POST request with typed response.
func (c *Client) Post(ctx context.Context, path string, body, result any, opts ...RequestOption) error {
	base, err := ValidateBaseURL(c.BaseURL)
	if err != nil {
		return err
	}
	validPath, err := ValidateRawPath(path)
	if err != nil {
		return err
	}
	fullURL := base + validPath
	var bodyBytes []byte
	if body != nil {
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	_, err = c.Do(req, result, opts...)
	return err
}

// Do executes an HTTP request with the retry policy of retry.go, reusing the same requestId across retries.
func (c *Client) Do(req *http.Request, result any, opts ...RequestOption) (*http.Response, error) {
	pinnedBase, err := ValidateBaseURL(c.BaseURL)
	if err != nil {
		return nil, err
	}
	baseParsed, err := url.Parse(pinnedBase)
	if err != nil || req.URL == nil || !strings.EqualFold(req.URL.Scheme, baseParsed.Scheme) || !strings.EqualFold(req.URL.Host, baseParsed.Host) {
		return nil, fmt.Errorf("refusing to send authenticated request to unpinned origin %q", req.URL)
	}

	ro := &requestOptions{
		maxRetries: 2,
		retryDelay: retryBase,
		headers:    make(map[string]string),
	}
	for _, opt := range opts {
		opt(ro)
	}
	ctx := req.Context()

	// Auto-generate requestId / Idempotency-Key for mutating calls if not provided
	isMutation := req.Method == http.MethodPost || req.Method == http.MethodPut ||
		req.Method == http.MethodPatch || req.Method == http.MethodDelete
	reqID := ro.requestID
	if reqID == "" && isMutation {
		reqID = randomRequestID()
	}
	if reqID != "" {
		if err := validateHeaderValue("X-Request-Id", reqID); err != nil {
			return nil, err
		}
	}
	// Whether a lost answer may be followed by a second send: a read, a call the server can deduplicate, or one with the caller's own requestId.
	repeatSafe := !isMutation || ro.repeatSafe || (ro.requestID != "" && !ro.generatedID)

	// Token injection
	if c.Credential != nil {
		tok, err := c.Credential.GetToken(ctx)
		if err != nil {
			// S15-19: a credential error is the answer, not a reason to send the call unauthenticated.
			return nil, fmt.Errorf("resolving credentials: %w", err)
		}
		if tok != "" {
			if err := validateHeaderValue("Authorization", tok); err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	reauthenticated := false

	req.Header.Set("Accept", "application/json, application/problem+json")
	req.Header.Set("User-Agent", "Egulu-Go-SDK/"+Version)

	if reqID != "" {
		req.Header.Set("X-Request-Id", reqID)
		req.Header.Set("Idempotency-Key", reqID)
	}

	if ro.validateOnly {
		q := req.URL.Query()
		q.Set("validateOnly", "true")
		req.URL.RawQuery = q.Encode()
	}

	for k, v := range ro.headers {
		if err := validateHeaderValue(k, v); err != nil {
			return nil, err
		}
		req.Header.Set(k, v)
	}

	var bodyBytes []byte
	if req.Body != nil {
		bodyBytes, _ = io.ReadAll(req.Body)
		req.Body.Close()
	}

	pause := func(d time.Duration) error {
		if ro.sleeper != nil {
			ro.sleeper(d)
			return ctx.Err()
		}
		return sleepContext(ctx, d)
	}

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		resp, respBytes, err := c.attempt(req, bodyBytes)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// No answer: the call may or may not have been applied, so only a repeat-safe call goes again.
			if repeatSafe && attempt < ro.maxRetries {
				if perr := pause(backoffDelay(attempt, ro.retryDelay, ro.jitter)); perr != nil {
					return nil, perr
				}
				continue
			}
			return nil, err
		}

		if resp.StatusCode == http.StatusNoContent {
			return resp, nil
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return resp, ParseProblem(resp.StatusCode, respBytes, resp.Header)
		}

		if resp.StatusCode >= 400 {
			// C-106: an exchanged token the server no longer accepts is exchanged again, once, and the call is repeated with the new one.
			if refresher, ok := c.Credential.(refreshableCredential); ok && resp.StatusCode == http.StatusUnauthorized && !reauthenticated && refresher.Exchanged() {
				reauthenticated = true
				refresher.Invalidate()
				if tok, err := c.Credential.GetToken(ctx); err == nil && tok != "" && validateHeaderValue("Authorization", tok) == nil {
					req.Header.Set("Authorization", "Bearer "+tok)
					attempt--
					continue
				}
			}

			if attempt < ro.maxRetries && shouldRetryStatus(resp.StatusCode, problemRetryable(respBytes)) {
				delay := backoffDelay(attempt, ro.retryDelay, ro.jitter)
				if hinted, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
					delay = hinted
				}
				if perr := pause(delay); perr != nil {
					return nil, perr
				}
				continue
			}

			return resp, ParseProblem(resp.StatusCode, respBytes, resp.Header)
		}

		if result != nil && len(respBytes) > 0 {
			if err := json.Unmarshal(respBytes, result); err != nil {
				return resp, err
			}
		}
		return resp, nil
	}
}

// attempt sends the request once under the client's timeout, which covers reading the body too: a stalled body
// no longer outlives it (C-156; S15-04).
func (c *Client) attempt(req *http.Request, body []byte) (*http.Response, []byte, error) {
	ctx := req.Context()
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	r := req.Clone(ctx)
	if len(body) > 0 {
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	httpClient := noRedirectClient(c.HTTPClient)
	resp, err := httpClient.Do(r)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	return resp, respBytes, nil
}

// Execute dispatches an operation by operationId.
func (c *Client) Execute(ctx context.Context, operationID string, params map[string]any, body any, opts ...RequestOption) (any, error) {
	base, err := ValidateBaseURL(c.BaseURL)
	if err != nil {
		return nil, err
	}
	meta, ok := Operations[operationID]
	if !ok {
		return nil, fmt.Errorf("unknown operation %q", operationID)
	}

	path := meta.Path
	pathParams := make(map[string]bool)
	headerNames := make(map[string]string)
	for _, p := range meta.Parameters {
		switch p.In {
		case "path":
			pathParams[p.Name] = true
			val, exists := params[p.Name]
			if !exists {
				return nil, fmt.Errorf("missing path parameter %q for %s", p.Name, operationID)
			}
			escaped, segErr := ValidatePathSegment(val, p.Name)
			if segErr != nil {
				return nil, segErr
			}
			path = strings.ReplaceAll(path, fmt.Sprintf("{%s}", p.Name), escaped)
		case "header":
			headerNames[strings.ToLower(p.Name)] = p.Name
		}
	}

	// Each parameter goes where the contract puts it (C-155): path, header or query.
	query := url.Values{}
	extraHeaders := make(map[string]string)
	for k, v := range params {
		if pathParams[k] || v == nil {
			continue
		}
		if name, ok := headerNames[strings.ToLower(k)]; ok {
			text := fmt.Sprint(v)
			if err := validateHeaderValue(name, text); err != nil {
				return nil, err
			}
			extraHeaders[name] = text
			continue
		}
		query.Set(k, fmt.Sprint(v))
	}

	// A mutation's requestId travels in the query as well as the headers, so handlers that read only the query deduplicate it (C-073).
	isMutation := meta.Method == http.MethodPost || meta.Method == http.MethodPut || meta.Method == http.MethodPatch || meta.Method == http.MethodDelete
	probe := &requestOptions{headers: map[string]string{}}
	for _, opt := range opts {
		opt(probe)
	}
	if isMutation && probe.requestID == "" {
		if given := query.Get("requestId"); given != "" {
			opts = append(opts, WithRequestID(given))
		} else {
			generated := randomRequestID()
			query.Set("requestId", generated)
			opts = append(opts, withGeneratedRequestID(generated))
		}
	} else if probe.requestID != "" && query.Get("requestId") == "" {
		query.Set("requestId", probe.requestID)
	}
	// A repeat is safe when the contract declares requestId (the server deduplicates) or the call is a wait.
	safeToRepeat := declaresRequestID(meta) || strings.HasSuffix(meta.Path, ":wait")
	for name, value := range extraHeaders {
		opts = append(opts, withHeader(name, value))
	}

	fullURL := base + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var bodyBytes []byte
	if body != nil {
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	} else if meta.HasBody && (meta.Method == http.MethodPost || meta.Method == http.MethodPut || meta.Method == http.MethodPatch) {
		bodyBytes = []byte("{}")
	}

	req, err := http.NewRequestWithContext(ctx, meta.Method, fullURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	var result map[string]any
	_, err = c.Do(req, &result, append(opts, withRepeatSafe(safeToRepeat))...)
	if err != nil {
		return nil, err
	}
	return result, nil
}
