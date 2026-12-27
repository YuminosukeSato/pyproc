package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func readReferenceCases(fixtureDir string) ([]referenceCase, error) {
	var manifest struct {
		Size    int
		Rows    string `json:"rows_sha256"`
		Version string `json:"model_sha256"`
	}
	manifestJSON, err := os.ReadFile(filepath.Join(fixtureDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	rowsFile, err := os.Open(filepath.Join(fixtureDir, "rows.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("open references: %w", err)
	}
	defer closeAndLogError(rowsFile)
	var references []referenceCase
	rowsHash := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(rowsFile, rowsHash))
	for scanner.Scan() {
		var reference referenceCase
		if err := json.Unmarshal(scanner.Bytes(), &reference); err != nil {
			return nil, fmt.Errorf("decode reference: %w", err)
		}
		if len(reference.Expected) != 2 || reference.Version == "" || reference.Version != manifest.Version {
			return nil, errors.New("invalid reference model or version")
		}
		references = append(references, reference)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan references: %w", err)
	}
	if len(references) == 0 || len(references) != manifest.Size || fmt.Sprintf("%x", rowsHash.Sum(nil)) != manifest.Rows {
		return nil, errors.New("reference count or SHA-256 mismatch")
	}
	return references, nil
}

type modelTiming struct {
	PID                    int
	Model                  int
	StartNS, EndNS, CallNS int64
	Failure                string `json:",omitempty"`
}

type requestSample struct {
	ID                                  string
	Row, Phase                          int
	ScheduledNS, SentNS, CompletedNS    int64
	LatencyNS, DispatchNS               int64
	Status, RequestBytes, ResponseBytes int
	Outcome                             string
	Failure                             string `json:",omitempty"`
	Stage                               string `json:",omitempty"`
	ResponseID                          string `json:",omitempty"`
	IntegrityError                      bool
	Calls                               []modelTiming `json:",omitempty"`
}

func (measurement *requestSample) classifyResponse(responseBody []byte, reference referenceCase, modelCount int) {
	if measurement.Status < 200 || measurement.Status >= 300 {
		measurement.Outcome = "http_failure"
		measurement.IntegrityError = measurement.Status == http.StatusBadGateway
		return
	}
	var reply inferenceResponse
	if err := json.Unmarshal(responseBody, &reply); err != nil {
		measurement.Outcome = "partial"
		return
	}
	measurement.ResponseID = reply.ID
	measurement.IntegrityError = reply.ID != measurement.ID
	if measurement.IntegrityError {
		measurement.Stage, measurement.Failure = "response", "id_mismatch"
	}
	for modelIndex, actual := range reply.Predictions {
		if actual.Model == nil || *actual.Model != modelIndex || modelIndex >= modelCount || actual.CallNS <= 0 {
			measurement.IntegrityError = true
			continue
		}
		measurement.Calls = append(measurement.Calls, modelTiming{
			actual.PID, *actual.Model, actual.Start, actual.End, actual.CallNS, actual.Failure,
		})
		if actual.Failure != "" && reply.Fallback != "" && actual.ID == measurement.ID {
			continue
		}
		if !actual.matchesCall(predictionRequest{inferenceRequest{measurement.ID, reference.Input}, modelIndex}, reference.Version) ||
			!actual.matchesReference(reference.Expected[modelIndex]) {
			measurement.IntegrityError = true
		}
	}
	expectedRanking := reference.TwoModelRanking
	if modelCount == 1 {
		expectedRanking = reference.SingleModelRanking
	}
	switch {
	case reply.Fallback != "":
		measurement.Outcome = "fallback"
	case len(reply.Predictions) < modelCount || len(reply.Top) < len(expectedRanking):
		measurement.Outcome = "partial"
	case measurement.IntegrityError || !slices.Equal(reply.Top, expectedRanking):
		measurement.Outcome = "wrong"
		measurement.IntegrityError = true
	case measurement.LatencyNS > int64(200*time.Millisecond):
		measurement.Outcome = "late"
	default:
		measurement.Outcome = "success"
	}
}

func sendScheduledRequest(
	client *http.Client, apiURL string, scheduledAt time.Time,
	measurement requestSample, reference referenceCase, modelCount int,
) requestSample {
	deadline := scheduledAt.Add(time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	measurement.LatencyNS = int64(time.Second)
	measurement.Outcome = "unsent"
	measurement.Stage, measurement.Failure = "dispatch", "deadline"
	requestBody, err := json.Marshal(inferenceRequest{measurement.ID, reference.Input})
	if err != nil {
		measurement.Failure = "encode_request"
		return measurement
	}
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(requestBody))
	if err != nil {
		measurement.Failure = "build_request"
		return measurement
	}
	if ctx.Err() != nil {
		return measurement
	}
	req.Header.Set("Content-Type", "application/json")
	sentAt := time.Now()
	if !sentAt.Before(deadline) {
		return measurement
	}
	measurement.SentNS = sentAt.UnixNano()
	measurement.DispatchNS = sentAt.Sub(scheduledAt).Nanoseconds()
	measurement.RequestBytes = len(requestBody)
	measurement.Outcome = "no_response"
	resp, err := client.Do(req)
	if err != nil {
		measurement.Stage, measurement.Failure = "response_headers", "transport"
		if ctx.Err() != nil {
			measurement.Failure = "deadline"
		}
		return measurement
	}
	defer closeAndLogError(resp.Body)
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	receivedAt := time.Now()
	if err != nil || receivedAt.After(deadline) {
		measurement.Stage, measurement.Failure = "response_body", "incomplete_body"
		if receivedAt.After(deadline) {
			measurement.Failure = "deadline"
		}
		return measurement
	}
	measurement.Stage, measurement.Failure = "", ""
	measurement.CompletedNS = receivedAt.UnixNano()
	measurement.LatencyNS = receivedAt.Sub(scheduledAt).Nanoseconds()
	measurement.ResponseBytes = len(responseBody)
	measurement.Status = resp.StatusCode
	measurement.classifyResponse(responseBody, reference, modelCount)
	return measurement
}

type loadPhase struct {
	RPS, Seconds, Planned, Sent                     int
	Outcomes                                        map[string]int
	IntegrityErrors                                 int
	SuccessPercent, Goodput                         float64
	AllMS, SuccessMS, DispatchLagMS                 []float64
	LowerBound, Invalid                             bool
	latenciesNS, successLatenciesNS, dispatchLagsNS []int64
}

func (stats *loadPhase) recordSample(measurement requestSample) {
	stats.Outcomes[measurement.Outcome]++
	stats.latenciesNS = append(stats.latenciesNS, measurement.LatencyNS)
	if measurement.IntegrityError {
		stats.IntegrityErrors++
	}
	if measurement.SentNS != 0 {
		stats.Sent++
		stats.dispatchLagsNS = append(stats.dispatchLagsNS, measurement.DispatchNS)
	}
	if measurement.Outcome == "success" {
		stats.successLatenciesNS = append(stats.successLatenciesNS, measurement.LatencyNS)
	}
}

func latencyPercentilesMS(durationsNS []int64) []float64 {
	if len(durationsNS) == 0 {
		return nil
	}
	slices.Sort(durationsNS)
	percentilesMS := make([]float64, 3)
	for i, percentile := range []int{50, 95, 99} {
		percentilesMS[i] = float64(durationsNS[(percentile*len(durationsNS)+99)/100-1]) / 1e6
	}
	return percentilesMS
}

func (stats *loadPhase) summarize() {
	stats.Goodput = float64(len(stats.successLatenciesNS)) / float64(stats.Seconds)
	stats.SuccessPercent = 100 * float64(len(stats.successLatenciesNS)) / float64(stats.Planned)
	stats.AllMS = latencyPercentilesMS(stats.latenciesNS)
	stats.SuccessMS = latencyPercentilesMS(stats.successLatenciesNS)
	stats.DispatchLagMS = latencyPercentilesMS(stats.dispatchLagsNS)
	stats.LowerBound = stats.Outcomes["unsent"]+stats.Outcomes["no_response"] > 0
	stats.Invalid = stats.IntegrityErrors > 0 || stats.Outcomes["no_response"] > 0 ||
		len(stats.latenciesNS) != stats.Planned || stats.Sent != stats.Planned ||
		len(stats.DispatchLagMS) == 0 || stats.DispatchLagMS[2] > 2
}

func parseLoadPlan(plan string) ([]loadPhase, error) {
	var phases []loadPhase
	for _, phaseSpec := range strings.Split(plan, ",") {
		rateText, durationText, ok := strings.Cut(phaseSpec, "x")
		rps, rateErr := strconv.Atoi(rateText)
		seconds, durationErr := strconv.Atoi(durationText)
		if !ok || rateErr != nil || durationErr != nil || rps < 1 || rps > 100000 || seconds < 1 || seconds > 86400 {
			return nil, fmt.Errorf("invalid RPSxSECONDS: %q", phaseSpec)
		}
		phases = append(phases, loadPhase{RPS: rps, Seconds: seconds, Planned: rps * seconds, Outcomes: make(map[string]int)})
	}
	return phases, nil
}

func replayLoadPlan(
	ctx, dispatchCtx context.Context, references []referenceCase, phases []loadPhase,
	apiURL string, orderSeed uint64, modelCount int, measurements chan<- requestSample,
) {
	var inFlight sync.WaitGroup
	client := newHTTPClient(2048)
	defer client.CloseIdleConnections()
	defer close(measurements)
	defer inFlight.Wait()
	rowOrder := rand.New(rand.NewPCG(orderSeed, 42)).Perm(len(references))
	requestCount := 0
	phaseStart := time.Now()
	for phaseIndex, phasePlan := range phases {
		for requestIndex := range phasePlan.Planned {
			scheduledAt := phaseStart.Add(time.Duration(requestIndex) * time.Second / time.Duration(phasePlan.RPS))
			if delay := time.Until(scheduledAt); delay > 0 {
				time.Sleep(delay)
			}
			if dispatchCtx.Err() != nil {
				return
			}
			rowIndex := rowOrder[requestCount%len(rowOrder)]
			requestCount++
			scheduledRequest := requestSample{
				ID:          fmt.Sprintf("%d-%d", orderSeed, requestCount),
				ScheduledNS: scheduledAt.UnixNano(), Row: rowIndex, Phase: phaseIndex,
			}
			inFlight.Go(func() {
				measurement := sendScheduledRequest(client, apiURL, scheduledAt, scheduledRequest, references[rowIndex], modelCount)
				select {
				case measurements <- measurement:
				case <-ctx.Done():
				}
			})
		}
		phaseStart = phaseStart.Add(time.Duration(phasePlan.Seconds) * time.Second)
	}
	if delay := time.Until(phaseStart); delay > 0 {
		time.Sleep(delay)
	}
}

func runLoadTest(args []string) (runErr error) {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	apiURL := flags.String("url", "http://127.0.0.1:8080/", "Go endpoint")
	fixtureDir := flags.String("data", "", "fixture directory")
	resultsDir := flags.String("out", "", "fresh results directory")
	orderSeed := flags.Uint64("seed", 101, "request order seed")
	modelCount := flags.Int("models", 2, "expected model count")
	verifyFullReplay := flags.Bool("verify", false, "require exactly one full pass with every request successful")
	loadPlan := flags.String("plan", "10x10", "comma-separated RPSxSECONDS phases")
	_ = flags.Parse(args)
	if *modelCount != 1 && *modelCount != 2 {
		return errors.New("models must be 1 or 2")
	}
	references, err := readReferenceCases(*fixtureDir)
	if err != nil {
		return err
	}
	phases, err := parseLoadPlan(*loadPlan)
	if err != nil {
		return err
	}
	if *verifyFullReplay && (len(phases) != 1 || phases[0].Planned != len(references)) {
		return errors.New("verification requires one phase with exactly as many requests as reference rows")
	}
	if err := os.Mkdir(*resultsDir, 0700); err != nil {
		return fmt.Errorf("create output folder: %w", err)
	}
	requestLog, err := os.Create(filepath.Join(*resultsDir, "requests.jsonl"))
	if err != nil {
		return fmt.Errorf("create raw log: %w", err)
	}
	defer func() { runErr = errors.Join(runErr, requestLog.Close()) }()
	logBuffer := bufio.NewWriter(requestLog)
	logEncoder := json.NewEncoder(logBuffer)
	measurements := make(chan requestSample, 1024)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// An integrity failure stops further dispatch. Keep recording every request
	// already in flight unless the log writer itself has failed.
	dispatchCtx, stopDispatch := context.WithCancel(ctx)
	defer stopDispatch()
	go replayLoadPlan(ctx, dispatchCtx, references, slices.Clone(phases), *apiURL, *orderSeed, *modelCount, measurements)
	for measurement := range measurements {
		phases[measurement.Phase].recordSample(measurement)
		if err := logEncoder.Encode(measurement); err != nil {
			return fmt.Errorf("write sample: %w", err)
		}
		if measurement.IntegrityError {
			stopDispatch()
		}
	}
	if err := logBuffer.Flush(); err != nil {
		return fmt.Errorf("flush raw log: %w", err)
	}
	hasInvalidPhase := false
	for i := range phases {
		phases[i].summarize()
		hasInvalidPhase = hasInvalidPhase || phases[i].Invalid
	}
	summaryJSON, err := json.MarshalIndent(struct {
		Version string
		Seed    uint64
		Models  int
		Phases  []loadPhase
	}{references[0].Version, *orderSeed, *modelCount, phases}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode summary: %w", err)
	}
	fmt.Println(string(summaryJSON))
	if err := os.WriteFile(filepath.Join(*resultsDir, "summary.json"), summaryJSON, 0600); err != nil {
		return fmt.Errorf("write summary: %w", err)
	}
	if hasInvalidPhase {
		return errors.New("invalid trial or integrity failure, inspect summary")
	}
	if *verifyFullReplay && phases[0].Outcomes["success"] != len(references) {
		return errors.New("reference replay incomplete, inspect summary")
	}
	return nil
}
