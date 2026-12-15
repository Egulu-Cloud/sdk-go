// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"errors"
	"testing"
)

func TestPaginateFollowsNextPageToken(t *testing.T) {
	pages := map[string][]int{"": {1, 2}, "a": {3}, "b": {4, 5}}
	next := map[string]string{"": "a", "a": "b", "b": ""}
	got, err := CollectAll(context.Background(), func(_ context.Context, token string) ([]int, string, error) {
		return pages[token], next[token], nil
	})
	if err != nil || len(got) != 5 || got[4] != 5 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestPaginateStopsAtTheFirstError(t *testing.T) {
	boom := errors.New("boom")
	calls := 0
	_, err := CollectAll(context.Background(), func(_ context.Context, token string) ([]int, string, error) {
		calls++
		return nil, "", boom
	})
	if !errors.Is(err, boom) || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}
