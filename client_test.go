// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

func TestDefaultEguluCredential(t *testing.T) {
	ctx := context.Background()

	// 1. Explicit token
	cred1 := NewDefaultEguluCredential("explicit-go-token")
	tok, err := cred1.GetToken(ctx)
	if err != nil || tok != "explicit-go-token" {
		t.Fatalf("expected explicit token, got %q (err: %v)", tok, err)
	}

	// 2. PLAT_ACCESS_TOKEN
	oldEnv := os.Getenv("PLAT_ACCESS_TOKEN")
	os.Setenv("PLAT_ACCESS_TOKEN", "env-go-token")
	defer os.Setenv("PLAT_ACCESS_TOKEN", oldEnv)

	cred2 := NewDefaultEguluCredential()
	tok2, err := cred2.GetToken(ctx)
	if err != nil || tok2 != "env-go-token" {
		t.Fatalf("expected env token, got %q (err: %v)", tok2, err)
	}
}

func TestProblemErrorParsing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		prob := map[string]any{
			"type":      "https://api.egulu.cloud/problems/quota-exceeded",
			"title":     "Quota Exceeded",
			"status":    409,
			"code":      "quota-exceeded",
			"detail":    "Limit reached",
			"retryable": false,
		}
		_ = json.NewEncoder(w).Encode(prob)
	}))
	defer server.Close()

	client := NewClient(WithBaseURL(server.URL), WithCredential(NewDefaultEguluCredential("tok")))
	_, err := client.Execute(context.Background(), "Instances_create", map[string]any{
		"project":  "p1",
		"location": "lab-de1",
	}, map[string]any{"fail": true})

	if err == nil {
		t.Fatal("expected error, got nil")
	}

	pe, ok := err.(*ProblemError)
	if !ok {
		t.Fatalf("expected *ProblemError, got %T: %v", err, err)
	}
	if pe.Status != 409 || pe.Code != "quota-exceeded" {
		t.Fatalf("unexpected problem fields: status=%d, code=%q", pe.Status, pe.Code)
	}
}

func TestLROWaitWithRetryAfter(t *testing.T) {
	waitCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		waitCount++
		if waitCount == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "projects/p1/locations/lab-de1/operations/op-1",
				"done": false,
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":     "projects/p1/locations/lab-de1/operations/op-1",
			"done":     true,
			"response": map[string]any{"state": "RUNNING"},
		})
	}))
	defer server.Close()

	client := NewClient(WithBaseURL(server.URL), WithCredential(NewDefaultEguluCredential("tok")))
	var delaysSlept []time.Duration
	sleeper := func(d time.Duration) {
		delaysSlept = append(delaysSlept, d)
	}

	op, err := Wait(context.Background(), client, "projects/p1/locations/lab-de1/operations/op-1", WithMaxAttempts(5), WithSleeper(sleeper))
	if err != nil {
		t.Fatalf("Wait failed: %v", err)
	}
	if !op.Done {
		t.Fatal("expected op.Done to be true")
	}
	if len(delaysSlept) != 1 || delaysSlept[0] != 2*time.Second {
		t.Fatalf("expected 1 delay of 2s from Retry-After, got %v", delaysSlept)
	}
}

func TestIdempotencyKeyReuseAcrossRetries(t *testing.T) {
	var mu sync.Mutex
	var reqIDs []string
	callCount := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		reqIDs = append(reqIDs, r.Header.Get("X-Request-Id"))
		count := callCount
		mu.Unlock()

		if count == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unavailable"})
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "inst-retried"})
	}))
	defer server.Close()

	client := NewClient(WithBaseURL(server.URL), WithCredential(NewDefaultEguluCredential("tok")))
	var slept []time.Duration
	sleeper := func(d time.Duration) {
		slept = append(slept, d)
	}

	_, err := client.Execute(context.Background(), "Instances_create", map[string]any{
		"project":  "p1",
		"location": "lab-de1",
	}, map[string]any{"test": true}, WithCustomRetry(2, 10*time.Millisecond, sleeper))

	if err != nil {
		t.Fatalf("expected success on retry, got err: %v", err)
	}

	if len(reqIDs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqIDs))
	}
	if reqIDs[0] == "" || reqIDs[0] != reqIDs[1] {
		t.Fatalf("expected identical requestId across retries, got %v", reqIDs)
	}
}

func TestPlanApplyHelpers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects/p1/locations/lab-de1/plans" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":   "plan-1",
				"digest": "sha256:123",
				"state":  "APPROVED",
			})
			return
		}
		if r.URL.Path == "/v1/projects/p1/locations/lab-de1/plans/plan-1:apply" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "op-apply",
				"done": true,
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := NewClient(WithBaseURL(server.URL), WithCredential(NewDefaultEguluCredential("tok")))
	plan, err := CreatePlan(context.Background(), client, "p1", "lab-de1", []any{"change1"})
	if err != nil {
		t.Fatalf("CreatePlan failed: %v", err)
	}
	if plan.Digest != "sha256:123" {
		t.Fatalf("unexpected plan digest: %s", plan.Digest)
	}

	op, err := ApplyPlan(context.Background(), client, "p1", "lab-de1", "plan-1", "sha256:123")
	if err != nil {
		t.Fatalf("ApplyPlan failed: %v", err)
	}
	if !op.Done {
		t.Fatalf("expected op.Done to be true")
	}
}

func TestCoreOperations(t *testing.T) {
	for _, expectedID := range []string{"Instances_create", "Plans_create", "Plans_apply", "LocationOperations_wait"} {
		if _, ok := Operations[expectedID]; !ok {
			t.Fatalf("missing expected operation %s", expectedID)
		}
	}
}
