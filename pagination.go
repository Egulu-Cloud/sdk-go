// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"iter"
)

// Paginate yields every item of a list operation, following nextPageToken until the server returns none (AIP-158).
// fetch gets the page token ("" for the first page) and returns that page's items and the next token. The sequence
// ends after the first error, which it yields once.
func Paginate[T any](ctx context.Context, fetch func(ctx context.Context, pageToken string) (items []T, next string, err error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		token := ""
		for {
			if err := ctx.Err(); err != nil {
				yield(zero, err)
				return
			}
			items, next, err := fetch(ctx, token)
			if err != nil {
				yield(zero, err)
				return
			}
			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}
			if next == "" {
				return
			}
			token = next
		}
	}
}

// CollectAll gathers every item of a list operation into a slice.
func CollectAll[T any](ctx context.Context, fetch func(ctx context.Context, pageToken string) ([]T, string, error)) ([]T, error) {
	var all []T
	for item, err := range Paginate(ctx, fetch) {
		if err != nil {
			return all, err
		}
		all = append(all, item)
	}
	return all, nil
}
