// Package parallel provides a generic worker pool for concurrent processing.
package parallel

import "sync"

// Run executes fn for each item using the given number of workers.
// The onResult callback is called sequentially from a single goroutine
// as results complete, making it safe to write to stdout without
// additional synchronization. Results are returned in input order.
func Run[T any, R any](items []T, workers int, fn func(T) R, onResult func(completed, total int, result R)) []R {
	total := len(items)
	if total == 0 {
		return nil
	}

	// Clamp workers to [1, len(items)].
	if workers < 1 {
		workers = 1
	}
	if workers > total {
		workers = total
	}

	// Sequential fast-path.
	if workers == 1 {
		results := make([]R, 0, total)
		for _, item := range items {
			r := fn(item)
			results = append(results, r)
			if onResult != nil {
				onResult(len(results), total, r)
			}
		}
		return results
	}

	type indexed struct {
		i int
		r R
	}
	jobs := make(chan int, total)
	resultsCh := make(chan indexed, total)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				resultsCh <- indexed{i, fn(items[i])}
			}
		})
	}

	// Send all jobs.
	for i := range items {
		jobs <- i
	}
	close(jobs)

	// Close results channel once all workers finish.
	go func() {
		wg.Wait()
		close(resultsCh)
	}()

	// Collect results sequentially, calling onResult for each as it
	// completes and storing it at its input position.
	results := make([]R, total)
	completed := 0
	for res := range resultsCh {
		results[res.i] = res.r
		completed++
		if onResult != nil {
			onResult(completed, total, res.r)
		}
	}

	return results
}
