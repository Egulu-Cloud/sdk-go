// SPDX-License-Identifier: Apache-2.0
// Command smoke runs the shared SDK smoke suite (sdk/smoke/scenarios.json) against a live API (W42b).
//
//	PLAT_SMOKE_BASE_URL=https://... PLAT_ACCESS_TOKEN=... go run ./cmd/smoke
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	sdk "egulu.cloud/sdk/go"
)

func main() {
	base := os.Getenv("PLAT_SMOKE_BASE_URL")
	if base == "" {
		fmt.Fprintln(os.Stderr, "PLAT_SMOKE_BASE_URL is not set")
		os.Exit(2)
	}
	path := "../../sdk/smoke/scenarios.json"
	if _, err := os.Stat(path); err != nil {
		path = "testdata/scenarios.json"
	}
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	steps, err := sdk.LoadSmokeSteps(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := sdk.NewClient(sdk.WithBaseURL(base), sdk.WithCredential(sdk.NewDefaultEguluCredential()))
	failures := sdk.RunSmoke(ctx, client, steps)
	for _, f := range failures {
		fmt.Fprintln(os.Stderr, "FAIL "+f)
	}
	if len(failures) > 0 {
		os.Exit(1)
	}
	fmt.Printf("ok: %d steps\n", len(steps))
}
