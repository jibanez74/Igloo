package scanner

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
)

// onDispatch and onResult run on the calling goroutine, which solely owns scan
// state, so they may touch report and index maps without locking.
// shouldContinue is a stop gate, not a pause: once false (or ctx canceled)
// nothing more is dispatched, though in-flight results are still delivered.
// A panic in run stops dispatch too; once the other jobs in flight are
// delivered it is raised again on the calling goroutine, with the worker's
// stack, where the scan's RecoverPanic reports it.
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
	panics := make(chan string, workers)
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			defer func() {
				value := recover()
				if value != nil {
					panics <- fmt.Sprintf("%v\n\nworker stack:\n%s", value, debug.Stack())
				}
			}()
			for job := range queue {
				results <- run(ctx, job)
			}
		})
	}
	// Closing the queue on every exit, a panic in onResult included, lets the
	// workers end; results holds one slot per worker, so none blocks sending.
	defer func() {
		close(queue)
		group.Wait()
	}()
	next, active := 0, 0
	var workerPanic string
	for next < len(jobs) || active > 0 {
		var dispatch chan J
		var job J
		ready := workerPanic == "" && next < len(jobs) && active < workers && ctx.Err() == nil && shouldContinue()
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
		case value := <-panics:
			active--
			if workerPanic == "" {
				workerPanic = value
			}
		}
	}
	if workerPanic != "" {
		panic("scan worker panicked: " + workerPanic)
	}
}
