package aws

import "sync"

// poolWorkers bounds concurrent per-item requests, such as one region and
// public-settings lookup per bucket or one tag read per IAM user.
const poolWorkers = 8

// forEachBounded calls fn for every index in [0, n) using at most poolWorkers goroutines.
func forEachBounded(n int, fn func(idx int)) {
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(poolWorkers, n) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for idx := range jobs {
				fn(idx)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
}
