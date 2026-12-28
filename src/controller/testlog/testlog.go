// Package testlog keeps what is logged, for tests.
package testlog

import (
	"context"
	"slices"
	"sync"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
)

// Into gives a context with a logger, and the lines that it has got.
func Into(ctx context.Context) (context.Context, func() []string) {
	var mu sync.Mutex
	var all []string
	log := funcr.NewJSON(func(line string) { mu.Lock(); defer mu.Unlock(); all = append(all, line) }, funcr.Options{})
	return logr.NewContext(ctx, log), func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(all) }
}
