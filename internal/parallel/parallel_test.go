package parallel_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/inode64/glus/internal/parallel"
)

func TestEachCallsEveryIndexOnceWithinTheWorkers(t *testing.T) {
	t.Parallel()

	const workers, count = 3, 100

	var (
		calls          [count]atomic.Int32
		running, worst atomic.Int32
	)

	parallel.Each(t.Context(), workers, count, func(index int) {
		now := running.Add(1)

		seen := worst.Load()
		for now > seen && !worst.CompareAndSwap(seen, now) {
			seen = worst.Load()
		}

		calls[index].Add(1)
		running.Add(-1)
	})

	for index := range calls {
		if got := calls[index].Load(); got != 1 {
			t.Errorf("index %d called %d times; want 1", index, got)
		}
	}

	if got := worst.Load(); got > workers {
		t.Errorf("%d calls at once; want at most %d", got, workers)
	}
}

func TestEachStopsWithTheContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	parallel.Each(ctx, 4, 10, func(index int) {
		t.Errorf("index %d called after the context was done", index)
	})
}
