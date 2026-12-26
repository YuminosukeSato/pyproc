package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// replayHistory reads windows of 100 history rows and shares the live adapter.
// Each goroutine does a single call at a time, including both models per row.
func replayHistory(
	ctx context.Context, handler inferenceHandler, history []referenceCase, parallelism int, batchDuration time.Duration,
) error {
	ctx, cancel := context.WithTimeout(ctx, batchDuration)
	defer cancel()
	batchStart := time.Now()
	completedRows := 0
	for ctx.Err() == nil {
		windowSize := min(100, len(history)-completedRows%len(history))
		rowErrors := make([]error, windowSize)
		var wg sync.WaitGroup
		for slot := range parallelism {
			wg.Go(func() {
				for offset := slot; offset < windowSize && ctx.Err() == nil; offset += parallelism {
					historyIndex := completedRows + offset
					reference := history[historyIndex%len(history)]
					historyReq := inferenceRequest{ID: fmt.Sprintf("history-%d", historyIndex), Input: reference.Input}
					rowCtx, cancelRow := context.WithTimeout(ctx, 150*time.Millisecond)
					for modelIndex := range handler.modelCount {
						var actual prediction
						modelCall := predictionRequest{historyReq, modelIndex}
						if err := handler.predict(rowCtx, modelCall, &actual); err != nil {
							if ctx.Err() == nil {
								rowErrors[offset] = fmt.Errorf("history row %d: %w", historyIndex, err)
							}
							break
						}
						if !actual.matchesCall(modelCall, reference.Version) || !actual.matchesReference(reference.Expected[modelIndex]) {
							rowErrors[offset] = fmt.Errorf("history integrity failure at row %d", historyIndex)
							break
						}
					}
					cancelRow()
					if rowErrors[offset] != nil {
						return
					}
				}
			})
		}
		wg.Wait()
		for _, err := range rowErrors {
			if err != nil {
				return err
			}
		}
		if ctx.Err() == nil {
			completedRows += windowSize
			log.Printf("batch completed=%d next=%d elapsed=%s", completedRows, completedRows%len(history), time.Since(batchStart))
		}
	}
	log.Printf("batch ended completed=%d elapsed=%s", completedRows, time.Since(batchStart))
	return nil
}
