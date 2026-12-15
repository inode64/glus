// Package parallel runs the steps of a job on several goroutines.
package parallel

import (
	"context"
	"sync"
	"sync/atomic"
)

// Readers bounds concurrent reads of independent package files. Even on a host with few processors,
// 16 readers cut the time over NFS to a quarter of that of one, and more took no less.
const Readers = 16

// Each calls step with every index below count, from at most workers goroutines at once, and returns when they are
// done. Once ctx is done it starts no more indexes, so some may be left without a call.
func Each(ctx context.Context, workers, count int, step func(index int)) {
	var (
		next  atomic.Int64
		group sync.WaitGroup
	)

	for range min(workers, count) {
		group.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= count {
					return
				}

				step(index)
			}
		})
	}

	group.Wait()
}
