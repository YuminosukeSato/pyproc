// Command inference provides a common HTTP endpoint and open-loop replay driver.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"
)

type inferenceInput struct {
	Tenant int    `json:"tenant,omitempty"`
	Ticket int    `json:"ticket,omitempty"`
	Text   string `json:"text,omitempty"`
	User   int    `json:"user,omitempty"`
	Items  []int  `json:"items,omitempty"`
}

type inferenceRequest struct {
	ID    string         `json:"id"`
	Input inferenceInput `json:"input"`
}

type predictionRequest struct {
	inferenceRequest
	Model int `json:"model"`
}

type prediction struct {
	ID      string    `json:"id,omitempty"`
	Tenant  int       `json:"tenant,omitempty"`
	Ticket  int       `json:"ticket,omitempty"`
	User    int       `json:"user,omitempty"`
	Model   *int      `json:"model"`
	Version string    `json:"version,omitempty"`
	Label   string    `json:"label,omitempty"`
	Scores  []float64 `json:"scores"`
	PID     int       `json:"pid,omitempty"`
	Start   int64     `json:"start_ns,omitempty"`
	End     int64     `json:"end_ns,omitempty"`
	Failure string    `json:"failure,omitempty"`
	CallNS  int64     `json:"call_ns,omitempty"`
}

type inferenceResponse struct {
	ID          string       `json:"id"`
	Predictions []prediction `json:"predictions,omitempty"`
	Top         []int        `json:"top,omitempty"`
	Fallback    string       `json:"fallback,omitempty"`
}

type referenceCase struct {
	Input              inferenceInput `json:"input"`
	Expected           []prediction   `json:"expected"`
	Version            string         `json:"version"`
	SingleModelRanking []int          `json:"top1"`
	TwoModelRanking    []int          `json:"top2"`
}

func (actual prediction) matchesCall(modelCall predictionRequest, expectedVersion string) bool {
	return actual.ID == modelCall.ID && actual.Tenant == modelCall.Input.Tenant &&
		actual.Ticket == modelCall.Input.Ticket && actual.User == modelCall.Input.User &&
		actual.Version == expectedVersion && actual.Model != nil && *actual.Model == modelCall.Model &&
		actual.PID > 0 && actual.Start > 0 && actual.End >= actual.Start && actual.Failure == ""
}

func (actual prediction) matchesReference(expected prediction) bool {
	if actual.Label != expected.Label || len(actual.Scores) == 0 || len(actual.Scores) != len(expected.Scores) {
		return false
	}
	for i, score := range actual.Scores {
		if !(math.Abs(score-expected.Scores[i]) <= 1e-5) {
			return false
		}
	}
	return true
}

// rankProducts orders equal scores by product ID, independent of input order.
func rankProducts(productIDs []int, predictions []prediction) []int {
	meanScores := make(map[int]float64, len(productIDs))
	for _, modelResult := range predictions {
		for i, productID := range productIDs {
			meanScores[productID] += modelResult.Scores[i] / float64(len(predictions))
		}
	}
	rankedIDs := slices.Clone(productIDs)
	slices.SortFunc(rankedIDs, func(a, b int) int {
		if meanScores[a] > meanScores[b] {
			return -1
		}
		if meanScores[a] < meanScores[b] {
			return 1
		}
		return a - b
	})
	return rankedIDs[:min(len(rankedIDs), 10)]
}

type predictFunc func(context.Context, predictionRequest, *prediction) error

type inferenceHandler struct {
	predict        predictFunc
	modelVersion   string
	modelCount     int
	admissionSlots chan struct{}
}

func (handler inferenceHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Millisecond)
	defer cancel()
	select {
	case handler.admissionSlots <- struct{}{}:
		defer func() { <-handler.admissionSlots }()
	case <-ctx.Done():
		return
	default:
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	var inferenceReq inferenceRequest
	if r.Method != "POST" ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&inferenceReq) != nil || inferenceReq.ID == "" {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	predictions := make([]prediction, handler.modelCount)
	modelErrors := make([]error, handler.modelCount)
	var modelCalls sync.WaitGroup
	for modelIndex := range handler.modelCount {
		modelCalls.Go(func() {
			callStart := time.Now()
			modelErrors[modelIndex] = handler.predict(ctx, predictionRequest{inferenceReq, modelIndex}, &predictions[modelIndex])
			predictions[modelIndex].CallNS = time.Since(callStart).Nanoseconds()
		})
	}
	modelCalls.Wait()
	reply := inferenceResponse{ID: inferenceReq.ID, Predictions: predictions}
	w.Header().Set("Content-Type", "application/json")
	needsFallback := ctx.Err() != nil
	for modelIndex, modelResult := range predictions {
		if modelErrors[modelIndex] != nil {
			failureKind := "call_error"
			if errors.Is(modelErrors[modelIndex], context.DeadlineExceeded) {
				failureKind = "deadline"
			} else if errors.Is(modelErrors[modelIndex], context.Canceled) {
				failureKind = "cancelled"
			}
			predictions[modelIndex] = prediction{
				ID: inferenceReq.ID, Model: &modelIndex,
				CallNS: modelResult.CallNS, Failure: failureKind,
			}
			needsFallback = true
			continue
		}
		if !modelResult.matchesCall(predictionRequest{inferenceReq, modelIndex}, handler.modelVersion) ||
			(inferenceReq.Input.User != 0 && len(modelResult.Scores) != len(inferenceReq.Input.Items)) {
			http.Error(w, "integrity violation", http.StatusBadGateway)
			return
		}
	}
	if needsFallback {
		reply.Fallback = "review"
		if inferenceReq.Input.User != 0 {
			reply.Fallback = "popular"
			reply.Top = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		}
	} else {
		if inferenceReq.Input.User != 0 {
			reply.Top = rankProducts(inferenceReq.Input.Items, predictions)
		}
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func verifyWorkerPredictions(
	ctx context.Context, handler inferenceHandler, workerCount int, reference referenceCase,
) error {
	for modelIndex := range handler.modelCount {
		probedPIDs := make(map[int]bool)
		for probeIndex := range workerCount {
			probeCall := predictionRequest{inferenceRequest{fmt.Sprintf("probe-%d-%d", modelIndex, probeIndex), reference.Input}, modelIndex}
			var probeResult prediction
			if err := handler.predict(ctx, probeCall, &probeResult); err != nil {
				return fmt.Errorf("probe model %d: %w", modelIndex, err)
			}
			if !probeResult.matchesCall(probeCall, reference.Version) ||
				!probeResult.matchesReference(reference.Expected[modelIndex]) ||
				probeResult.PID <= 0 || probedPIDs[probeResult.PID] {
				return fmt.Errorf("invalid or duplicate worker probe for model %d, pid %d", modelIndex, probeResult.PID)
			}
			probedPIDs[probeResult.PID] = true
		}
	}
	return nil
}
