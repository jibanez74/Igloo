package scanner

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunWorkersDeliversEveryResultOnTheCaller(t *testing.T) {
	jobs := make([]int, 50)
	for i := range jobs {
		jobs[i] = i
	}
	var inFlight, peak atomic.Int32
	var mu sync.Mutex
	seen := make(map[int]bool)
	dispatched := 0
	// Jobs block until the pool is saturated once, so the observed peak proves
	// the worker bound rather than the scheduler's timing.
	release := make(chan struct{})
	var saturated sync.Once
	RunWorkers(context.Background(), 3, jobs, func() bool { return true },
		func(_ context.Context, job int) int {
			current := inFlight.Add(1)
			for {
				previous := peak.Load()
				if current <= previous || peak.CompareAndSwap(previous, current) {
					break
				}
			}
			if current == 3 {
				saturated.Do(func() { close(release) })
			}
			<-release
			inFlight.Add(-1)
			return job * 2
		},
		func(int) {
			mu.Lock()
			dispatched++
			mu.Unlock()
		},
		func(result int) {
			mu.Lock()
			seen[result/2] = true
			mu.Unlock()
		})
	if dispatched != len(jobs) || len(seen) != len(jobs) || peak.Load() != 3 {
		t.Fatalf("dispatched=%d results=%d peak=%d", dispatched, len(seen), peak.Load())
	}
}

func TestRunWorkersDropsRemainingJobsWhenStoppedOrCanceled(t *testing.T) {
	jobs := []int{1, 2, 3, 4, 5}
	stopped := false
	dispatched, results := 0, 0
	RunWorkers(context.Background(), 2, jobs, func() bool { return !stopped },
		func(_ context.Context, job int) int { return job },
		func(int) { dispatched++ },
		func(int) {
			results++
			stopped = true
		})
	// The gate is a stop, not a pause: once the first result closes it the
	// remaining jobs are dropped, only in-flight ones finish, and every
	// dispatched job still reports back.
	if dispatched >= len(jobs) || results != dispatched {
		t.Fatalf("stopped dispatch: dispatched=%d results=%d", dispatched, results)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results = 0
	RunWorkers(ctx, 2, jobs, func() bool { return true },
		func(_ context.Context, job int) int { return job },
		func(int) { t.Fatal("dispatched after cancellation") },
		func(int) { results++ })
	if results != 0 {
		t.Fatalf("canceled context delivered %d results", results)
	}
}

// runUntilPanic runs work on its own goroutine and returns what it panicked
// with, failing the test if it hangs instead.
func runUntilPanic(t *testing.T, work func()) any {
	t.Helper()
	recovered := make(chan any, 1)
	go func() {
		defer func() { recovered <- recover() }()
		work()
	}()
	select {
	case value := <-recovered:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("RunWorkers hung after a panic")
		return nil
	}
}

func TestRunWorkersRaisesAWorkerPanicOnTheCaller(t *testing.T) {
	jobs := make([]int, 100)
	for i := range jobs {
		jobs[i] = i
	}
	dispatched, delivered := 0, 0
	value := runUntilPanic(t, func() {
		RunWorkers(context.Background(), 2, jobs, func() bool { return true },
			func(_ context.Context, job int) int {
				if job == 2 {
					panic("job 2 exploded")
				}
				return job
			},
			func(int) { dispatched++ },
			func(int) { delivered++ })
	})
	message, ok := value.(string)
	raised := ok && strings.Contains(message, "job 2 exploded") && strings.Contains(message, "worker stack")
	if !raised {
		t.Fatalf("panic = %v, want the worker's value and stack", value)
	}
	// Dispatch stops at the panic, and every other job in flight reports back.
	if dispatched == len(jobs) || delivered != dispatched-1 {
		t.Fatalf("dispatched=%d delivered=%d", dispatched, delivered)
	}
}

func TestRunWorkersEndsItsWorkersWhenOnResultPanics(t *testing.T) {
	jobs := make([]int, 20)
	var running atomic.Int32
	value := runUntilPanic(t, func() {
		RunWorkers(context.Background(), 3, jobs, func() bool { return true },
			func(_ context.Context, job int) int {
				running.Add(1)
				defer running.Add(-1)
				return job
			},
			func(int) {},
			func(int) { panic("result exploded") })
	})
	if value != "result exploded" {
		t.Fatalf("panic = %v, want the onResult panic", value)
	}
	if running.Load() != 0 {
		t.Fatalf("%d workers still running after RunWorkers returned", running.Load())
	}
}
