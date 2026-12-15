// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

// C-155 (header parameters travel as headers), C-156 (one retry policy) and the Go half of C-073.

type recordedRequest struct {
	method string
	url    string
	header http.Header
}

// scripted serves scripted answers: each step writes the response or returns true to cut the connection.
func scripted(t *testing.T, step func(n int, w http.ResponseWriter, r *http.Request) (drop bool)) (*Client, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, recordedRequest{r.Method, r.URL.String(), r.Header.Clone()})
		n := len(seen)
		mu.Unlock()
		if step(n, w, r) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("no hijacker")
			}
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(WithBaseURL(server.URL), WithCredential(NewDefaultEguluCredential("tok")))
	return client, func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), seen...)
	}
}

func writeProblem(w http.ResponseWriter, status int, code string, retryable bool, extra map[string]string) {
	w.Header().Set("Content-Type", "application/problem+json")
	for k, v := range extra {
		w.Header().Set(k, v)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "code": code, "title": code, "retryable": retryable})
}

var instance = map[string]any{"project": "p1", "location": "lab-de1", "instance": "vm-1"}

func with(extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range instance {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestC155HeaderParameterIsSentAsHeaderNeverAsQuery(t *testing.T) {
	client, seen := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
		return false
	})
	if _, err := client.Execute(context.Background(), "Instances_update", with(map[string]any{"if-match": `"5"`}), map[string]any{"labels": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Execute(context.Background(), "Instances_update", with(nil), map[string]any{"labels": map[string]any{}}, WithIfMatch(`"7"`)); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if got[0].header.Get("If-Match") != `"5"` {
		t.Fatalf("if-match not sent as a header: %v", got[0].header)
	}
	if u := got[0].url; containsFold(u, "if-match") {
		t.Fatalf("if-match leaked into the query: %s", u)
	}
	if got[1].header.Get("If-Match") != `"7"` {
		t.Fatalf("WithIfMatch not sent: %v", got[1].header)
	}
}

func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			a, b := s[i+j], sub[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestC073RequestIDTravelsInTheQueryAsWellAsTheHeaders(t *testing.T) {
	client, seen := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
		return false
	})
	if _, err := client.Execute(context.Background(), "Instances_create", with(map[string]any{"instanceId": "vm-1"}), map[string]any{"machineType": "vm.s1"}); err != nil {
		t.Fatal(err)
	}
	got := seen()[0]
	header := got.header.Get("Idempotency-Key")
	if header == "" {
		t.Fatal("no Idempotency-Key header")
	}
	if q := mustQuery(t, got.url).Get("requestId"); q != header {
		t.Fatalf("query requestId %q must equal the header %q: handlers that read only the query deduplicate on it", q, header)
	}
}

func TestC156BackoffIsExponentialWithFullJitterAndCapped(t *testing.T) {
	half := func(max time.Duration) time.Duration { return max / 2 }
	for attempt, want := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond} {
		if got := backoffDelay(attempt, retryBase, half); got != want {
			t.Fatalf("attempt %d: got %v want %v", attempt, got, want)
		}
	}
	if got := backoffDelay(40, retryBase, func(max time.Duration) time.Duration { return max - 1 }); got > retryCap {
		t.Fatalf("backoff exceeded the cap: %v", got)
	}
	distinct := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		distinct[backoffDelay(3, retryBase, nil)] = true
	}
	if len(distinct) < 10 {
		t.Fatalf("jitter must spread the delays, got %d distinct values", len(distinct))
	}
}

func TestC156RetryAfterBothFormsCapped(t *testing.T) {
	now := time.Now()
	if d, ok := parseRetryAfter("2", now); !ok || d != 2*time.Second {
		t.Fatalf("delta-seconds: %v %v", d, ok)
	}
	if d, ok := parseRetryAfter("86400", now); !ok || d != 60*time.Second {
		t.Fatalf("cap: %v %v", d, ok)
	}
	if d, ok := parseRetryAfter(now.Add(5*time.Second).UTC().Format(http.TimeFormat), now); !ok || d <= 0 || d > 6*time.Second {
		t.Fatalf("http-date: %v %v", d, ok)
	}
	if _, ok := parseRetryAfter("soon", now); ok {
		t.Fatal("garbage must be ignored")
	}
}

func TestC156A503RetriesWithJitterHugeRetryAfterIsCappedAndRetryableFalseStops(t *testing.T) {
	client, seen := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		switch n {
		case 1:
			writeProblem(w, 503, "unavailable", true, nil)
		case 2:
			writeProblem(w, 503, "unavailable", true, map[string]string{"Retry-After": "86400"})
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
		return false
	})
	var slept []time.Duration
	_, err := client.Execute(context.Background(), "Instances_get", with(nil), nil,
		WithCustomRetry(3, retryBase, func(d time.Duration) { slept = append(slept, d) }),
		WithJitter(func(max time.Duration) time.Duration { return max / 2 }))
	if err != nil {
		t.Fatal(err)
	}
	if len(slept) != 2 || slept[0] != 100*time.Millisecond || slept[1] != 60*time.Second {
		t.Fatalf("unexpected sleeps %v", slept)
	}
	if len(seen()) != 3 {
		t.Fatalf("want 3 requests, got %d", len(seen()))
	}

	client, seen = scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		writeProblem(w, 503, "unavailable", false, nil)
		return false
	})
	_, err = client.Execute(context.Background(), "Instances_get", with(nil), nil, WithCustomRetry(2, retryBase, func(time.Duration) {}))
	if pe, ok := err.(*ProblemError); !ok || pe.Status != 503 {
		t.Fatalf("want the 503 problem, got %v", err)
	}
	if len(seen()) != 1 {
		t.Fatalf("a problem that says retryable=false must not be retried, got %d requests", len(seen()))
	}
}

func TestC156RetryableConflictRequestInProgressIsRetriedWithTheSameRequestID(t *testing.T) {
	client, seen := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		if n == 1 {
			writeProblem(w, 409, "request-in-progress", true, nil)
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"name":"op-1"}`))
		return false
	})
	if _, err := client.Execute(context.Background(), "Instances_create", with(map[string]any{"instanceId": "vm-1"}), map[string]any{}, WithCustomRetry(2, retryBase, func(time.Duration) {})); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if len(got) != 2 || got[0].header.Get("Idempotency-Key") != got[1].header.Get("Idempotency-Key") {
		t.Fatalf("want 2 requests with one key, got %v", got)
	}
}

func TestC073LostAnswerRepeatsAMutationOnlyWhenTheServerCanDeduplicateIt(t *testing.T) {
	drop := func(n int, w http.ResponseWriter, r *http.Request) bool { return true }
	noSleep := WithCustomRetry(2, retryBase, func(time.Duration) {})

	// ServiceAccountKeys_create declares no requestId in the contract: sending it twice could mint two credentials.
	client, seen := scripted(t, drop)
	if _, err := client.Execute(context.Background(), "ServiceAccountKeys_create", map[string]any{"project": "p1", "serviceAccount": "ci"}, map[string]any{}, noSleep); err == nil {
		t.Fatal("expected an error")
	}
	if len(seen()) != 1 {
		t.Fatalf("no requestId in the contract: want 1 request, got %d", len(seen()))
	}

	// Instances_create declares requestId.
	client, seen = scripted(t, drop)
	_, _ = client.Execute(context.Background(), "Instances_create", with(map[string]any{"instanceId": "vm-1"}), map[string]any{}, noSleep)
	if len(seen()) != 3 {
		t.Fatalf("requestId declared: want 3 requests, got %d", len(seen()))
	}

	// An explicit requestId from the caller makes any mutation repeat-safe.
	client, seen = scripted(t, drop)
	_, _ = client.Execute(context.Background(), "ServiceAccountKeys_create", map[string]any{"project": "p1", "serviceAccount": "ci"}, map[string]any{}, noSleep, WithRequestID("mine-1"))
	if len(seen()) != 3 {
		t.Fatalf("explicit requestId: want 3 requests, got %d", len(seen()))
	}

	// A read is always repeat-safe.
	client, seen = scripted(t, drop)
	_, _ = client.Execute(context.Background(), "Instances_get", with(nil), nil, noSleep)
	if len(seen()) != 3 {
		t.Fatalf("read: want 3 requests, got %d", len(seen()))
	}
}

func TestC156ContextCancelsTheSleepBetweenAttempts(t *testing.T) {
	client, _ := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		writeProblem(w, 503, "unavailable", true, map[string]string{"Retry-After": "30"})
		return false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := client.Execute(ctx, "Instances_get", with(nil), nil)
	if err == nil {
		t.Fatal("expected the context error")
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("the sleep ignored the context: %v", time.Since(started))
	}
}

func TestC156ClientTimeoutIsApplied(t *testing.T) {
	client, _ := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		time.Sleep(2 * time.Second)
		return false
	})
	client.Timeout = 200 * time.Millisecond
	started := time.Now()
	_, err := client.Execute(context.Background(), "ServiceAccountKeys_create", map[string]any{"project": "p1", "serviceAccount": "ci"}, map[string]any{})
	if err == nil {
		t.Fatal("expected a timeout")
	}
	if time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("Client.Timeout was not applied: %v", time.Since(started))
	}
}

func TestC156WaitPollsUnderTheClientTimeoutAndKeepsTheRealStatus(t *testing.T) {
	op := "projects/p1/locations/lab-de1/operations/op-1"
	client, seen := scripted(t, func(n int, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.Header().Set("Retry-After", "3")
			_ = json.NewEncoder(w).Encode(map[string]any{"name": op, "done": false})
			return false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": op, "done": true, "error": map[string]any{"code": "quota-exceeded", "title": "Quota exceeded", "status": 409}})
		return false
	})
	client.Timeout = 30 * time.Second
	var slept []time.Duration
	_, err := Wait(context.Background(), client, op, WithSleeper(func(d time.Duration) { slept = append(slept, d) }))
	pe, ok := err.(*ProblemError)
	if !ok || pe.Status != 409 || pe.Code != "quota-exceeded" {
		t.Fatalf("want the Operation's own problem, got %v", err)
	}
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Fatalf("Retry-After header not honoured: %v", slept)
	}
	hold := mustQuery(t, seen()[0].url).Get("timeout")
	secs, _ := strconv.Atoi(hold[:len(hold)-1])
	if secs <= 0 || secs >= 30 {
		t.Fatalf("the :wait hold %q must be shorter than the 30 s client timeout", hold)
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}
