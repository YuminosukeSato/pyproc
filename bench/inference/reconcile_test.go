package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestReconcileReplay(t *testing.T) {
	// #116 numbers requests across phases, and records them in completion order.
	const summary = `{"Seed":101,"Phases":[{"RPS":2,"Seconds":1,"Planned":2},{"RPS":1,"Seconds":1,"Planned":1}]}`
	const first = `{"ID":"101-1","Phase":0,"SentNS":1,"CompletedNS":2,"Outcome":"success"}` + "\n"
	const second = `{"ID":"101-2","Phase":0,"SentNS":1,"CompletedNS":2,"Outcome":"success"}` + "\n"
	const third = `{"ID":"101-3","Phase":1,"SentNS":1,"CompletedNS":2,"Outcome":"success"}` + "\n"
	tests := []struct {
		name, log string
		want      []replayIssue
	}{
		{"complete out of order", third + second + first, nil},
		{"legacy missing response", first + second + `{"ID":"101-3","Phase":1,"SentNS":1,"Outcome":"no_response","Failure":"deadline"}`,
			[]replayIssue{{ID: "101-3", Stage: "response", Failure: "deadline"}}},
		{"multiple losses", `{"ID":"101-2","Phase":0,"Outcome":"unsent"}`,
			[]replayIssue{{ID: "101-2", Stage: "dispatch", Failure: "unsent"}, {ID: "101-1", Stage: "schedule", Failure: "missing_record"}, {ID: "101-3", Stage: "schedule", Failure: "missing_record"}}},
		{"same count hides duplicate", first + first + third,
			[]replayIssue{{ID: "101-1", Stage: "schedule", Failure: "duplicate_id"}, {ID: "101-2", Stage: "schedule", Failure: "missing_record"}}},
		{"wrong seed", first + second + strings.Replace(third, "101-3", "102-3", 1),
			[]replayIssue{{ID: "102-3", Stage: "schedule", Failure: "unexpected_id"}, {ID: "101-3", Stage: "schedule", Failure: "missing_record"}}},
		{"wrong phase", first + second + strings.Replace(third, `"Phase":1`, `"Phase":0`, 1),
			[]replayIssue{{ID: "101-3", Stage: "schedule", Failure: "wrong_phase"}}},
		{"wrong reply", first + second + `{"ID":"101-3","Phase":1,"SentNS":1,"CompletedNS":2,"ResponseID":"99-1","Outcome":"wrong","IntegrityError":true}`,
			[]replayIssue{{ID: "101-3", Stage: "response", Failure: "id_mismatch", ResponseID: "99-1"}}},
		{"duplicate response", strings.Replace(first, `"Phase":0`, `"Phase":0,"ResponseID":"101-1"`, 1) + second + strings.Replace(third, `"Phase":1`, `"Phase":1,"ResponseID":"101-1"`, 1),
			[]replayIssue{{ID: "101-3", Stage: "response", Failure: "duplicate_id", ResponseID: "101-1"}, {ID: "101-3", Stage: "response", Failure: "id_mismatch", ResponseID: "101-1"}}},
		{"malformed line does not hide later losses", first + "{\n" + third,
			[]replayIssue{{Stage: "log", Failure: "invalid_record_line_2"}, {ID: "101-2", Stage: "schedule", Failure: "missing_record"}}},
		{"body failure", first + second + `{"ID":"101-3","Phase":1,"SentNS":1,"Outcome":"no_response","Stage":"response_body","Failure":"incomplete_body"}`,
			[]replayIssue{{ID: "101-3", Stage: "response_body", Failure: "incomplete_body"}}},
		{"silent loss", first + second + `{"ID":"101-3","Phase":1,"SentNS":1,"Outcome":"success"}`,
			[]replayIssue{{ID: "101-3", Stage: "response", Failure: "missing_completion"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, data := range map[string]string{"summary.json": summary, "requests.jsonl": tc.log} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			err := reconcileReplay([]string{"-dir", dir}, &out)
			if (err != nil) != (len(tc.want) > 0) {
				t.Fatalf("reconcile: %v, report: %s", err, out.String())
			}
			var report replayReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Planned != 3 || len(report.Issues) != len(tc.want) {
				t.Fatalf("report: %+v", report)
			}
			for i, want := range tc.want {
				if report.Issues[i] != want {
					t.Errorf("issue %d: %+v, want %+v", i, report.Issues[i], want)
				}
			}
		})
	}
}

func TestFailureStages(t *testing.T) {
	client := newHTTPClient(1)
	expired := sendScheduledRequest(client, "http://127.0.0.1", time.Now().Add(-2*time.Second), requestSample{ID: "101-7"}, referenceCase{}, 1)
	if expired.Stage != "dispatch" || expired.Failure != "deadline" || expired.ID != "101-7" {
		t.Fatalf("expired: %+v", expired)
	}
	wrong := requestSample{ID: "101-1", Status: 200}
	wrong.classifyResponse([]byte(`{"id":"101-2"}`), referenceCase{}, 1)
	if wrong.ResponseID != "101-2" || !wrong.IntegrityError {
		t.Fatalf("wrong response: %+v", wrong)
	}
}

func TestHandlerTrace(t *testing.T) {
	var trace bytes.Buffer
	handler := inferenceHandler{modelCount: 1, admissionSlots: make(chan struct{}, 1), trace: &traceLog{encoder: json.NewEncoder(&trace)}}
	handler.predict = func(context.Context, predictionRequest, *prediction) error { return context.DeadlineExceeded }
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":"101-1","input":{"text":"secret"}}`)))
	if strings.Contains(trace.String(), "secret") {
		t.Fatal("logged input")
	}
	decoder := json.NewDecoder(&trace)
	for _, stage := range []string{"accepted", "model_start", "model_end", "response"} {
		var event struct{ ID, Stage, Failure string }
		if err := decoder.Decode(&event); err != nil || event.ID != "101-1" || event.Stage != stage {
			t.Fatalf("stage %s: %+v %v", stage, event, err)
		}
		if stage == "model_end" && event.Failure != "deadline" {
			t.Fatalf("missing call failure: %+v", event)
		}
	}
}

func TestOneMissingResponseInvalidatesPhase(t *testing.T) {
	stats := loadPhase{Seconds: 1, Planned: 2, Outcomes: make(map[string]int)}
	stats.recordSample(requestSample{ID: "101-1", SentNS: 1, CompletedNS: 2, Outcome: "success", LatencyNS: 1e6})
	stats.recordSample(requestSample{ID: "101-2", SentNS: 1, Outcome: "no_response", LatencyNS: 1e9})
	stats.summarize()
	if !stats.Invalid || !stats.LowerBound || stats.SuccessPercent != 50 {
		t.Fatalf("one loss must invalidate the trial and retain the denominator: %+v", stats)
	}
}

type brokenTransport struct{ bodyOnly bool }

func (b brokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	if !b.bodyOnly {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}, nil
}

func TestResponseLossStages(t *testing.T) {
	for _, tc := range []struct{ stage, failure string }{
		{"response_headers", "transport"}, {"response_body", "incomplete_body"},
	} {
		client := &http.Client{Transport: brokenTransport{bodyOnly: tc.stage == "response_body"}}
		got := sendScheduledRequest(client, "http://example.invalid", time.Now(), requestSample{ID: "101-17"}, referenceCase{}, 1)
		if got.Stage != tc.stage || got.Failure != tc.failure || got.ID != "101-17" || got.Outcome != "no_response" || got.SentNS == 0 || got.CompletedNS != 0 {
			t.Fatalf("loss at %s: %+v", tc.stage, got)
		}
	}
}
