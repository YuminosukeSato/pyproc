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
	durationsNS := []int64{9e6, 7e6, 8e6, 2e6, 1e6, 6e6, 5e6, 4e6, 3e6, 10e6}
	if percentilesMS := latencyPercentilesMS(durationsNS); !slices.Equal(percentilesMS, []float64{5, 10, 10}) || latencyPercentilesMS(nil) != nil {
		t.Fatalf("nearest ranks: %v", percentilesMS)
	}
}

func TestScheduledDenominator(t *testing.T) {
	stats := loadPhase{Seconds: 2, Planned: 4, Outcomes: make(map[string]int)}
	stats.recordSample(requestSample{SentNS: 1, Outcome: "success", LatencyNS: 1e6})
	stats.recordSample(requestSample{SentNS: 1, Outcome: "http_failure", LatencyNS: 2e6})
	stats.recordSample(requestSample{SentNS: 1, Outcome: "no_response", LatencyNS: 1e9})
	stats.recordSample(requestSample{Outcome: "unsent", LatencyNS: 1e9})
	stats.summarize()
	if stats.SuccessPercent != 25 || stats.Goodput != 0.5 || !stats.Invalid || !stats.LowerBound || stats.Sent != 3 ||
		stats.AllMS[2] != 1000 || stats.SuccessMS[2] != 1 {
		t.Fatalf("summary: %+v", stats)
	}
}

func TestCorrectness(t *testing.T) {
	reference := referenceCase{
		Input:           inferenceInput{User: 42, Items: []int{7, 2}},
		Expected:        []prediction{{Scores: []float64{0.6, 0.4}}, {Scores: []float64{0.4, 0.6}}},
		TwoModelRanking: []int{2, 7}, Version: "v1",
	}
	if ranking := rankProducts(reference.Input.Items, reference.Expected); !slices.Equal(ranking, reference.TwoModelRanking) {
		t.Fatalf("ties: %v", ranking)
	}
	for _, tc := range []struct {
		change, wantOutcome string
		wantIntegrityError  bool
	}{
		{"ok", "success", false}, {"tolerance", "success", false}, {"wrong score", "wrong", true}, {"reordered", "wrong", true},
		{"missing", "partial", false}, {"fallback", "fallback", false}, {"bad id fallback", "fallback", true}, {"other user", "wrong", true},
		{"other version", "wrong", true}, {"late", "late", false}, {"429", "http_failure", false}, {"502", "http_failure", true},
	} {
		t.Run(tc.change, func(t *testing.T) {
			measurement := requestSample{ID: "live", Status: 200, LatencyNS: 200e6}
			reply := inferenceResponse{ID: measurement.ID, Top: reference.TwoModelRanking}
			for modelIndex, modelResult := range reference.Expected {
				modelResult.Scores = slices.Clone(modelResult.Scores)
				modelResult.Model, modelResult.User, modelResult.ID, modelResult.Version =
					&modelIndex, 42, measurement.ID, reference.Version
				modelResult.PID, modelResult.Start, modelResult.End, modelResult.CallNS = 1, 1, 2, 3
				reply.Predictions = append(reply.Predictions, modelResult)
			}
			switch tc.change {
			case "tolerance":
				reply.Predictions[0].Scores[0] += 0.000009
			case "wrong score":
				reply.Predictions[0].Scores[0] += 0.000011
			case "reordered":
				reply.Top = []int{7, 2}
			case "missing":
				reply.Predictions = reply.Predictions[:1]
			case "fallback":
				reply.Fallback = "popular"
			case "bad id fallback":
				reply.ID = "stale"
				reply.Fallback = "popular"
			case "other version":
				reply.Predictions[0].Version = "stale"
			case "other user":
				reply.Predictions[1].User = 41
			case "late":
				measurement.LatencyNS++
			case "429":
				measurement.Status = 429
			case "502":
				measurement.Status = 502
			}
			responseBody, err := json.Marshal(reply)
			if err != nil {
				t.Fatal(err)
			}
			measurement.classifyResponse(responseBody, reference, 2)
			if measurement.Outcome != tc.wantOutcome || measurement.IntegrityError != tc.wantIntegrityError {
				t.Fatalf("result: %+v", measurement)
			}
		})
	}
}

func TestTicketTenantAndLabel(t *testing.T) {
	ticketCall := predictionRequest{inferenceRequest{ID: "k", Input: inferenceInput{Tenant: 3, Ticket: 1}}, 1}
	otherTenantResult := prediction{
		Tenant: 4, Ticket: 1, ID: "k", Version: "v", Model: new(1),
		PID: 1, Start: 1, End: 2, Label: "critical", Scores: []float64{1},
	}
	if otherTenantResult.matchesCall(ticketCall, "v") ||
		otherTenantResult.matchesReference(prediction{Label: "routine", Scores: otherTenantResult.Scores}) {
		t.Fatal("mixed tenants or labels")
	}
	otherTenantResult.Scores = []float64{math.NaN()}
	if otherTenantResult.matchesReference(otherTenantResult) {
		t.Fatal("accepted NaN")
	}
}

func TestCommonDeadlineAndAdmission(t *testing.T) {
	var modelDeadlines [2]time.Time
	var startedCalls atomic.Int32
	bothCallsStarted := make(chan struct{})
	handler := inferenceHandler{modelCount: 2, admissionSlots: make(chan struct{}, 1), modelVersion: "v"}
	handler.predict = func(ctx context.Context, modelCall predictionRequest, predictionResult *prediction) error {
		modelDeadlines[modelCall.Model], _ = ctx.Deadline()
		if startedCalls.Add(1) == 2 {
			close(bothCallsStarted)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-bothCallsStarted:
		}
		*predictionResult = prediction{
			ID: modelCall.ID, Model: &modelCall.Model, PID: 1, Start: 1, End: 2,
			Version: "v", Tenant: 1, Ticket: 1, Label: "ok", Scores: []float64{1},
		}
		return nil
	}
	submitTicket := func() *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"a","input":{"tenant":1,"ticket":1,"text":"test"}}`)))
		return recorder
	}
	recorder := submitTicket()
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "predictions") ||
		modelDeadlines[0].IsZero() || modelDeadlines[0] != modelDeadlines[1] {
		t.Fatalf("parallel calls: %s", recorder.Body)
	}
	handler.predict = func(context.Context, predictionRequest, *prediction) error { return errors.New("test failure") }
	if fallbackBody := submitTicket().Body.String(); !strings.Contains(fallbackBody, "review") || strings.Count(fallbackBody, "call_error") != 2 {
		t.Fatal("did not mark fallback")
	}
	handler.admissionSlots = make(chan struct{})
	if submitTicket().Code != http.StatusTooManyRequests {
		t.Fatal("no admission rejection")
	}
}

func TestInvalidPlan(t *testing.T) {
	for _, plan := range []string{"0x1", "100x-1", "3", "100x1,", "bad"} {
		if _, err := parseLoadPlan(plan); err == nil {
			t.Fatalf("accepted %q", plan)
		}
	}
}

func TestUnsent(t *testing.T) {
	measurement := sendScheduledRequest(newHTTPClient(1), "http://127.0.0.1", time.Now().Add(-2*time.Second), requestSample{}, referenceCase{}, 2)
	if measurement.Outcome != "unsent" || measurement.SentNS != 0 || measurement.LatencyNS != 1e9 {
		t.Fatalf("expired: %+v", measurement)
	}
}

func TestBatchRejectsStalePrediction(t *testing.T) {
	handler := inferenceHandler{modelCount: 1, modelVersion: "new"}
	handler.predict = func(_ context.Context, modelCall predictionRequest, predictionResult *prediction) error {
		if !strings.HasPrefix(modelCall.ID, "history-") {
			return errors.New("missing history prefix")
		}
		*predictionResult = prediction{ID: modelCall.ID, Version: "old", Scores: []float64{1}}
		return nil
	}
	history := []referenceCase{{Version: "new", Expected: []prediction{{Scores: []float64{1}}}}}
	if err := replayHistory(t.Context(), handler, history, 1, time.Second); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("stale history result: %v", err)
	}
}

func TestRejectMissingPredictionMetadata(t *testing.T) {
	reference := referenceCase{Version: "v", Expected: []prediction{{Scores: []float64{1}}}}
	for _, invalidMetadata := range []string{"", `"model":null,`, `"model":0,"pid":0,`, `"model":0,"start_ns":4,`, `"model":0,"call_ns":0,`} {
		measurement := requestSample{ID: "a", Status: 200}
		responseBody := `{"id":"a","predictions":[{"version":"v","id":"a","scores":[1],"pid":5,"start_ns":1,"end_ns":3,"call_ns":9,` + invalidMetadata + `"label":""}]}`
		measurement.classifyResponse([]byte(responseBody), reference, 1)
		if !measurement.IntegrityError || measurement.Outcome == "success" {
			t.Errorf("accepted %s", responseBody)
		}
	}
}

func TestInvalidPhaseInReport(t *testing.T) {
	for _, measurement := range []requestSample{{SentNS: 1, Outcome: "no_response"}, {SentNS: 1, Outcome: "wrong", IntegrityError: true}} {
		stats := loadPhase{Seconds: 1, Planned: 1, Outcomes: make(map[string]int)}
		stats.recordSample(measurement)
		stats.summarize()
		if !stats.Invalid {
			t.Errorf("invalid phase accepted: %+v", stats)
		}
	}
}
