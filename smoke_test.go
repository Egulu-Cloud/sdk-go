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
)

func smokeScenariosPath() string {
	if _, err := os.Stat("../../sdk/smoke/scenarios.json"); err == nil {
		return "../../sdk/smoke/scenarios.json"
	}
	return "testdata/scenarios.json"
}

func smokeServer(t *testing.T, steps []SmokeStep) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	queue := append([]SmokeStep(nil), steps...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		step := queue[0]
		queue = queue[1:]
		mu.Unlock()
		ct := "application/json"
		if step.Mock.Status >= 400 {
			ct = "application/problem+json"
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(step.Mock.Status)
		_ = json.NewEncoder(w).Encode(step.Mock.Body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSharedSmokeSuiteAgainstItsMock(t *testing.T) {
	steps, err := LoadSmokeSteps(smokeScenariosPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := smokeServer(t, steps)
	client := NewClient(WithBaseURL(srv.URL), WithCredential(NewDefaultEguluCredential("tok")))
	if failures := RunSmoke(context.Background(), client, steps); len(failures) != 0 {
		t.Fatalf("failures: %v", failures)
	}
}

func TestSharedSmokeSuiteFailsOnAWrongExpectation(t *testing.T) {
	steps, err := LoadSmokeSteps(smokeScenariosPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := smokeServer(t, steps)
	steps[1].Expect.Status = []int{500}
	client := NewClient(WithBaseURL(srv.URL), WithCredential(NewDefaultEguluCredential("tok")))
	if failures := RunSmoke(context.Background(), client, steps); len(failures) != 1 {
		t.Fatalf("want one failure, got %v", failures)
	}
}
