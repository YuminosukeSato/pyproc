package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// runBatch reads windows of 100 history rows and shares the live adapter.
// Each goroutine does a single call at a time, including both models per row.
func runBatch(ctx context.Context, a api, rows []fixture, slots int, duration time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	start := time.Now()
	completed := 0
	for ctx.Err() == nil {
		n := min(100, len(rows)-completed%len(rows))
		errs := make([]error, n)
		var wg sync.WaitGroup
		for worker := range slots {
			wg.Go(func() {
				for i := worker; i < n && ctx.Err() == nil; i += slots {
					index := completed + i
					f := rows[index%len(rows)]
					req := request{ID: fmt.Sprintf("history-%d", index), Input: f.Input}
					item, stop := context.WithTimeout(ctx, 150*time.Millisecond)
					for m := range a.models {
						var p prediction
						q := call{req, m}
						if err := a.predict(item, q, &p); err != nil {
							if ctx.Err() == nil {
								errs[i] = fmt.Errorf("history row %d: %w", index, err)
							}
							break
						}
						if !p.matches(q, f.Version) || !p.correct(f.Expected[m]) {
							errs[i] = fmt.Errorf("history integrity failure at row %d", index)
							break
						}
					}
					stop()
					if errs[i] != nil {
						return
					}
				}
			})
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return err
			}
		}
		if ctx.Err() == nil {
			completed += n
			log.Printf("batch completed=%d next=%d elapsed=%s", completed, completed%len(rows), time.Since(start))
		}
	}
	log.Printf("batch ended completed=%d elapsed=%s", completed, time.Since(start))
	return nil
}
