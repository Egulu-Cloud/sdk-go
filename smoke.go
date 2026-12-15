// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
)

// SmokeStep is one step of the shared smoke suite (sdk/smoke/scenarios.json).
type SmokeStep struct {
	Name      string         `json:"name"`
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params"`
	Expect    struct {
		Kind   string `json:"kind"`
		Status []int  `json:"status"`
	} `json:"expect"`
	Mock struct {
		Status int `json:"status"`
		Body   any `json:"body"`
	} `json:"mock"`
}

// LoadSmokeSteps reads the shared scenario file.
func LoadSmokeSteps(path string) ([]SmokeStep, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Steps []SmokeStep `json:"steps"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Steps, nil
}

// RunSmoke runs every step against the client and returns the failures (none means the suite passed).
func RunSmoke(ctx context.Context, client *Client, steps []SmokeStep) []string {
	var failures []string
	for _, step := range steps {
		result, err := client.Execute(ctx, step.Operation, step.Params, nil)
		var failure string
		var problem *ProblemError
		switch {
		case err == nil && step.Expect.Kind != "ok":
			failure = "expected a problem, got a success"
		case err == nil && result == nil:
			failure = "expected a JSON body"
		case err != nil && errors.As(err, &problem):
			if step.Expect.Kind != "problem" || !slices.Contains(step.Expect.Status, problem.Status) {
				failure = fmt.Sprintf("unexpected problem %d %s", problem.Status, problem.Code)
			}
		case err != nil:
			failure = err.Error()
		}
		if failure != "" {
			failures = append(failures, step.Name+": "+failure)
		}
	}
	return failures
}
