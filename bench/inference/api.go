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

type input struct {
	Tenant int    `json:"tenant,omitempty"`
	Ticket int    `json:"ticket,omitempty"`
	Text   string `json:"text,omitempty"`
	User   int    `json:"user,omitempty"`
	Items  []int  `json:"items,omitempty"`
}

type request struct {
	ID    string `json:"id"`
	Input input  `json:"input"`
}

type call struct {
	request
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

type response struct {
	ID          string       `json:"id"`
	Predictions []prediction `json:"predictions,omitempty"`
	Top         []int        `json:"top,omitempty"`
	Fallback    string       `json:"fallback,omitempty"`
}

type fixture struct {
	Input    input        `json:"input"`
	Expected []prediction `json:"expected"`
	Version  string       `json:"version"`
	Top1     []int        `json:"top1"`
	Top2     []int        `json:"top2"`
}

func (p prediction) matches(q call, version string) bool {
	return p.ID == q.ID && p.Tenant == q.Input.Tenant && p.Ticket == q.Input.Ticket &&
		p.User == q.Input.User && p.Version == version && p.Model != nil && *p.Model == q.Model &&
		p.PID > 0 && p.Start > 0 && p.End >= p.Start && p.Failure == ""
}

func (p prediction) correct(want prediction) bool {
	if p.Label != want.Label || len(p.Scores) == 0 || len(p.Scores) != len(want.Scores) {
		return false
	}
	for i, x := range p.Scores {
		if !(math.Abs(x-want.Scores[i]) <= 1e-5) {
			return false
		}
	}
	return true
}

// rank orders equal scores by product ID, independent of input order.
func rank(items []int, ps []prediction) []int {
	scores := make(map[int]float64, len(items))
	for _, p := range ps {
		for i, item := range items {
			scores[item] += p.Scores[i] / float64(len(ps))
		}
	}
	ids := slices.Clone(items)
	slices.SortFunc(ids, func(a, b int) int {
		if scores[a] > scores[b] {
			return -1
		}
		if scores[a] < scores[b] {
			return 1
		}
		return a - b
	})
	return ids[:min(len(ids), 10)]
}

type invoke func(context.Context, call, *prediction) error

type api struct {
	predict invoke
	version string
	models  int
	active  chan struct{}
}

func (a api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Millisecond)
	defer cancel()
	select {
	case a.active <- struct{}{}:
		defer func() { <-a.active }()
	case <-ctx.Done():
		return
	default:
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	var req request
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req) != nil || req.ID == "" {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	ps := make([]prediction, a.models)
	errs := make([]error, a.models)
	var wg sync.WaitGroup
	for i := range a.models {
		wg.Go(func() {
			start := time.Now()
			errs[i] = a.predict(ctx, call{req, i}, &ps[i])
			ps[i].CallNS = time.Since(start).Nanoseconds()
		})
	}
	wg.Wait()
	out := response{ID: req.ID, Predictions: ps}
	w.Header().Set("Content-Type", "application/json")
	failed := ctx.Err() != nil
	for i, p := range ps {
		if errs[i] != nil {
			reason := "call_error"
			if errors.Is(errs[i], context.DeadlineExceeded) {
				reason = "deadline"
			} else if errors.Is(errs[i], context.Canceled) {
				reason = "cancelled"
			}
			ps[i] = prediction{ID: req.ID, Model: &i, CallNS: p.CallNS, Failure: reason}
			failed = true
			continue
		}
		if !p.matches(call{req, i}, a.version) || (req.Input.User != 0 && len(p.Scores) != len(req.Input.Items)) {
			http.Error(w, "integrity violation", http.StatusBadGateway)
			return
		}
	}
	if failed {
		out.Fallback = "review"
		if req.Input.User != 0 {
			out.Fallback = "popular"
			out.Top = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		}
	} else {
		if req.Input.User != 0 {
			out.Top = rank(req.Input.Items, ps)
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func verifyWorkers(ctx context.Context, a api, workers int, f fixture) error {
	for i := range a.models {
		seen := make(map[int]bool)
		for n := range workers {
			q := call{request{fmt.Sprintf("probe-%d-%d", i, n), f.Input}, i}
			var p prediction
			if err := a.predict(ctx, q, &p); err != nil {
				return fmt.Errorf("probe model %d: %w", i, err)
			}
			if !p.matches(q, f.Version) || !p.correct(f.Expected[i]) || p.PID <= 0 || seen[p.PID] {
				return fmt.Errorf("invalid or duplicate worker probe for model %d, pid %d", i, p.PID)
			}
			seen[p.PID] = true
		}
	}
	return nil
}
