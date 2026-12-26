package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPercentiles(t *testing.T) {
	xs := []int64{9e6, 7e6, 8e6, 2e6, 1e6, 6e6, 5e6, 4e6, 3e6, 10e6}
	if got := percentiles(xs); !slices.Equal(got, []float64{5, 10, 10}) || percentiles(nil) != nil {
		t.Fatalf("nearest ranks: %v", got)
	}
}

func TestScheduledDenominator(t *testing.T) {
	p := phase{Seconds: 2, Planned: 4, Outcomes: make(map[string]int)}
	p.record(sample{SentNS: 1, Outcome: "success", LatencyNS: 1e6})
	p.record(sample{SentNS: 1, Outcome: "http_failure", LatencyNS: 2e6})
	p.record(sample{SentNS: 1, Outcome: "no_response", LatencyNS: 1e9})
	p.record(sample{Outcome: "unsent", LatencyNS: 1e9})
	p.summarize()
	if p.SuccessPercent != 25 || p.Goodput != 0.5 || !p.Invalid || !p.LowerBound || p.Sent != 3 || p.AllMS[2] != 1000 || p.SuccessMS[2] != 1 {
		t.Fatalf("summary: %+v", p)
	}
}

func TestCorrectness(t *testing.T) {
	f := fixture{Input: input{User: 42, Items: []int{7, 2}}, Expected: []prediction{{Scores: []float64{0.6, 0.4}}, {Scores: []float64{0.4, 0.6}}}, Top2: []int{2, 7}, Version: "v1"}
	if got := rank(f.Input.Items, f.Expected); !slices.Equal(got, f.Top2) {
		t.Fatalf("ties: %v", got)
	}
	for _, tc := range []struct {
		change, want string
		integrity    bool
	}{
		{"ok", "success", false}, {"tolerance", "success", false}, {"wrong score", "wrong", true}, {"reordered", "wrong", true},
		{"missing", "partial", false}, {"fallback", "fallback", false}, {"bad id fallback", "fallback", true}, {"other user", "wrong", true},
		{"other version", "wrong", true}, {"late", "late", false}, {"429", "http_failure", false}, {"502", "http_failure", true},
	} {
		t.Run(tc.change, func(t *testing.T) {
			s := sample{ID: "live", Status: 200, LatencyNS: 200e6}
			out := response{ID: s.ID, Top: f.Top2}
			for i, p := range f.Expected {
				p.Scores = slices.Clone(p.Scores)
				p.Model, p.User, p.ID, p.Version = &i, 42, s.ID, f.Version
				p.PID, p.Start, p.End, p.CallNS = 1, 1, 2, 3
				out.Predictions = append(out.Predictions, p)
			}
			switch tc.change {
			case "tolerance":
				out.Predictions[0].Scores[0] += 0.000009
			case "wrong score":
				out.Predictions[0].Scores[0] += 0.000011
			case "reordered":
				out.Top = []int{7, 2}
			case "missing":
				out.Predictions = out.Predictions[:1]
			case "fallback":
				out.Fallback = "popular"
			case "bad id fallback":
				out.ID = "stale"
				out.Fallback = "popular"
			case "other version":
				out.Predictions[0].Version = "stale"
			case "other user":
				out.Predictions[1].User = 41
			case "late":
				s.LatencyNS++
			case "429":
				s.Status = 429
			case "502":
				s.Status = 502
			}
			b, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			s.check(b, f, 2)
			if s.Outcome != tc.want || s.IntegrityError != tc.integrity {
				t.Fatalf("result: %+v", s)
			}
		})
	}
}

func TestTicketTenantAndLabel(t *testing.T) {
	q := call{request{ID: "k", Input: input{Tenant: 3, Ticket: 1}}, 1}
	p := prediction{Tenant: 4, Ticket: 1, ID: "k", Version: "v", Model: new(1), PID: 1, Start: 1, End: 2, Label: "critical", Scores: []float64{1}}
	if p.matches(q, "v") || p.correct(prediction{Label: "routine", Scores: p.Scores}) {
		t.Fatal("mixed tenants or labels")
	}
	p.Scores = []float64{math.NaN()}
	if p.correct(p) {
		t.Fatal("accepted NaN")
	}
}

func TestCommonDeadlineAndAdmission(t *testing.T) {
	var deadlines [2]time.Time
	var started atomic.Int32
	both := make(chan struct{})
	a := api{models: 2, active: make(chan struct{}, 1), version: "v"}
	a.predict = func(ctx context.Context, q call, p *prediction) error {
		deadlines[q.Model], _ = ctx.Deadline()
		if started.Add(1) == 2 {
			close(both)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-both:
		}
		*p = prediction{ID: q.ID, Model: &q.Model, PID: 1, Start: 1, End: 2, Version: "v", Tenant: 1, Ticket: 1, Label: "ok", Scores: []float64{1}}
		return nil
	}
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"a","input":{"tenant":1,"ticket":1,"text":"test"}}`)))
		return w
	}
	w := post()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "predictions") || deadlines[0].IsZero() || deadlines[0] != deadlines[1] {
		t.Fatalf("parallel calls: %s", w.Body)
	}
	a.predict = func(context.Context, call, *prediction) error { return errors.New("test failure") }
	if res := post().Body.String(); !strings.Contains(res, "review") || strings.Count(res, "call_error") != 2 {
		t.Fatal("did not mark fallback")
	}
	a.active = make(chan struct{})
	if post().Code != http.StatusTooManyRequests {
		t.Fatal("no admission rejection")
	}
}

func TestInvalidPlan(t *testing.T) {
	for _, plan := range []string{"0x1", "100x-1", "3", "100x1,", "bad"} {
		if _, err := parsePlan(plan); err == nil {
			t.Fatalf("accepted %q", plan)
		}
	}
}

func TestUnsent(t *testing.T) {
	s := send(newClient(1), "http://127.0.0.1", time.Now().Add(-2*time.Second), sample{}, fixture{}, 2)
	if s.Outcome != "unsent" || s.SentNS != 0 || s.LatencyNS != 1e9 {
		t.Fatalf("expired: %+v", s)
	}
}

func TestBatchRejectsStalePrediction(t *testing.T) {
	a := api{models: 1, version: "new"}
	a.predict = func(_ context.Context, q call, p *prediction) error {
		if !strings.HasPrefix(q.ID, "history-") {
			return errors.New("missing history prefix")
		}
		*p = prediction{ID: q.ID, Version: "old", Scores: []float64{1}}
		return nil
	}
	rows := []fixture{{Version: "new", Expected: []prediction{{Scores: []float64{1}}}}}
	if err := runBatch(t.Context(), a, rows, 1, time.Second); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("stale history result: %v", err)
	}
}

func TestRejectMissingPredictionMetadata(t *testing.T) {
	f := fixture{Version: "v", Expected: []prediction{{Scores: []float64{1}}}}
	for _, fields := range []string{"", `"model":null,`, `"model":0,"pid":0,`, `"model":0,"start_ns":4,`, `"model":0,"call_ns":0,`} {
		s := sample{ID: "a", Status: 200}
		body := `{"id":"a","predictions":[{"version":"v","id":"a","scores":[1],"pid":5,"start_ns":1,"end_ns":3,"call_ns":9,` + fields + `"label":""}]}`
		s.check([]byte(body), f, 1)
		if !s.IntegrityError || s.Outcome == "success" {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestInvalidPhaseInReport(t *testing.T) {
	for _, s := range []sample{{SentNS: 1, Outcome: "no_response"}, {SentNS: 1, Outcome: "wrong", IntegrityError: true}} {
		p := phase{Seconds: 1, Planned: 1, Outcomes: make(map[string]int)}
		p.record(s)
		p.summarize()
		if !p.Invalid {
			t.Errorf("invalid phase accepted: %+v", p)
		}
	}
}
