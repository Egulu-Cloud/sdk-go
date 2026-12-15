// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSlice7A_RejectsInsecureBaseURLsAndAllowsLoopback(t *testing.T) {
	badURLs := []string{
		"http://api.egulu.cloud",
		"http://10.0.0.8:8080",
		"https://user:pass@api.egulu.cloud",
		"https://api.egulu.cloud?x=1",
		"https://api.egulu.cloud#frag",
	}
	for _, bad := range badURLs {
		cli := NewClient(WithBaseURL(bad), WithCredential(NewDefaultEguluCredential("tok")))
		if _, err := cli.Execute(context.Background(), "Locations_list", nil, nil); err == nil {
			t.Fatalf("expected error for insecure BaseURL %q", bad)
		}
	}

	if got, err := ValidateBaseURL("http://127.0.0.1:8080/"); err != nil || got != "http://127.0.0.1:8080" {
		t.Fatalf("expected loopback http to pass, got %q err=%v", got, err)
	}
}

func TestSlice7A_RejectsNonCanonicalLRONamesAndPathTraversal(t *testing.T) {
	cli := NewClient(WithBaseURL("https://api.egulu.cloud"), WithCredential(NewDefaultEguluCredential("tok")))
	for _, badOp := range []string{
		"../../admin/secret",
		"projects/../locations/lab-de1/operations/op-1",
		"projects/p1/locations/lab-de1/operations/..",
		"projects/p1/locations/lab-de1/operations/.",
		"https://evil.example/v1/operations/op-1",
		"projects/p1/locations/lab-de1/operations/op/extra",
	} {
		if _, err := Wait(context.Background(), cli, badOp, WithMaxAttempts(1)); err == nil {
			t.Fatalf("expected Wait to reject non-canonical LRO %q", badOp)
		}
	}

	if _, err := cli.Execute(context.Background(), "Instances_get", map[string]any{
		"project":  "..",
		"location": "lab-de1",
		"instance": "vm-1",
	}, nil); err == nil {
		t.Fatal("expected Execute to reject '..' project segment")
	}

	if _, err := CreatePlan(context.Background(), cli, "p1", "../evil", nil); err == nil {
		t.Fatal("expected CreatePlan to reject '../evil' location")
	}
}

func TestSlice7A_RefusesHTTPRedirectsWithoutForwardingBearerToken(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://127.0.0.1:9/leaked", http.StatusFound)
	}))
	defer srv.Close()

	cli := NewClient(WithBaseURL(srv.URL), WithCredential(NewDefaultEguluCredential("secret-tok")))
	_, err := cli.Execute(context.Background(), "Locations_list", nil, nil, WithCustomRetry(0, 0, nil))
	if err == nil {
		t.Fatal("expected redirect response to fail closed")
	}
	var prob *ProblemError
	if !errors.As(err, &prob) || prob.Status != http.StatusFound {
		t.Fatalf("expected 302 ProblemError, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 request without following redirect, got %d", hits.Load())
	}
}
