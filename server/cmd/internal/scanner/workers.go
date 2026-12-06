package scanner

import (
	"context"
	"sync"
)

// onDispatch and onResult run on the calling goroutine, which solely owns scan
// state, so they may touch report and index maps without locking.
// shouldContinue is a stop gate, not a pause: once false (or ctx canceled)
// nothing more is dispatched, though in-flight results are still delivered.
func RunWorkers[J, R any](
	ctx context.Context,
	workers int,
	jobs []J,
	shouldContinue func() bool,
	run func(context.Context, J) R,
	onDispatch func(J),
	onResult func(R),
) {
	queue := make(chan J)
	results := make(chan R, workers)
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for job := range queue {
				results <- run(ctx, job)
			}
		})
	}
	defer group.Wait()
	next, active := 0, 0
	for next < len(jobs) || active > 0 {
		var dispatch chan J
		var job J
		ready := next < len(jobs) && active < workers && ctx.Err() == nil && shouldContinue()
		if ready {
			job = jobs[next]
			dispatch = queue
		}
		idle := active == 0 && dispatch == nil
		if idle {
			break
		}
		select {
		case dispatch <- job:
			next++
			active++
			onDispatch(job)
		case result := <-results:
			active--
			onResult(result)
		}
	}
	close(queue)
}
