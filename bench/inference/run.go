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

func readFixtures(data string) ([]fixture, error) {
	var manifest struct {
		Size    int
		Rows    string `json:"rows_sha256"`
		Version string `json:"model_sha256"`
	}
	b, err := os.ReadFile(filepath.Join(data, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	f, err := os.Open(filepath.Join(data, "rows.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("open references: %w", err)
	}
	defer closeReader(f)
	var rows []fixture
	h := sha256.New()
	s := bufio.NewScanner(io.TeeReader(f, h))
	for s.Scan() {
		var row fixture
		if err := json.Unmarshal(s.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("decode reference: %w", err)
		}
		if len(row.Expected) != 2 || row.Version == "" || row.Version != manifest.Version {
			return nil, errors.New("invalid reference model or version")
		}
		rows = append(rows, row)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("scan references: %w", err)
	}
	if len(rows) == 0 || len(rows) != manifest.Size || fmt.Sprintf("%x", h.Sum(nil)) != manifest.Rows {
		return nil, errors.New("reference count or SHA-256 mismatch")
	}
	return rows, nil
}

type timing struct {
	PID                    int
	Model                  int
	StartNS, EndNS, CallNS int64
	Failure                string `json:",omitempty"`
}

type sample struct {
	ID                                  string
	Row, Phase                          int
	ScheduledNS, SentNS, CompletedNS    int64
	LatencyNS, DispatchNS               int64
	Status, RequestBytes, ResponseBytes int
	Outcome                             string
	Failure                             string `json:",omitempty"`
	IntegrityError                      bool
	Calls                               []timing `json:",omitempty"`
}

func (s *sample) check(body []byte, f fixture, models int) {
	if s.Status < 200 || s.Status >= 300 {
		s.Outcome = "http_failure"
		s.IntegrityError = s.Status == http.StatusBadGateway
		return
	}
	var out response
	if err := json.Unmarshal(body, &out); err != nil {
		s.Outcome = "partial"
		return
	}
	s.IntegrityError = out.ID != s.ID
	for i, p := range out.Predictions {
		if p.Model == nil || *p.Model != i || i >= models || p.CallNS <= 0 {
			s.IntegrityError = true
			continue
		}
		s.Calls = append(s.Calls, timing{p.PID, *p.Model, p.Start, p.End, p.CallNS, p.Failure})
		if p.Failure != "" && out.Fallback != "" && p.ID == s.ID {
			continue
		}
		if !p.matches(call{request{s.ID, f.Input}, i}, f.Version) || !p.correct(f.Expected[i]) {
			s.IntegrityError = true
		}
	}
	top := f.Top2
	if models == 1 {
		top = f.Top1
	}
	switch {
	case out.Fallback != "":
		s.Outcome = "fallback"
	case len(out.Predictions) < models || len(out.Top) < len(top):
		s.Outcome = "partial"
	case s.IntegrityError || !slices.Equal(out.Top, top):
		s.Outcome = "wrong"
		s.IntegrityError = true
	case s.LatencyNS > int64(200*time.Millisecond):
		s.Outcome = "late"
	default:
		s.Outcome = "success"
	}
}

func send(client *http.Client, url string, at time.Time, s sample, f fixture, models int) sample {
	deadline := at.Add(time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	s.LatencyNS = int64(time.Second)
	s.Outcome = "unsent"
	b, err := json.Marshal(request{s.ID, f.Input})
	if err != nil {
		return s
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(b))
	if err != nil || ctx.Err() != nil {
		return s
	}
	req.Header.Set("Content-Type", "application/json")
	now := time.Now()
	if !now.Before(deadline) {
		return s
	}
	s.SentNS = now.UnixNano()
	s.DispatchNS = now.Sub(at).Nanoseconds()
	s.RequestBytes = len(b)
	s.Outcome = "no_response"
	res, err := client.Do(req)
	if err != nil {
		s.Failure = "transport"
		if ctx.Err() != nil {
			s.Failure = "deadline"
		}
		return s
	}
	defer closeReader(res.Body)
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	end := time.Now()
	if err != nil || end.After(deadline) {
		s.Failure = "incomplete_body"
		if end.After(deadline) {
			s.Failure = "deadline"
		}
		return s
	}
	s.CompletedNS = end.UnixNano()
	s.LatencyNS = end.Sub(at).Nanoseconds()
	s.ResponseBytes = len(data)
	s.Status = res.StatusCode
	s.check(data, f, models)
	return s
}

type phase struct {
	RPS, Seconds, Planned, Sent     int
	Outcomes                        map[string]int
	IntegrityErrors                 int
	SuccessPercent, Goodput         float64
	AllMS, SuccessMS, DispatchLagMS []float64
	LowerBound, Invalid             bool
	all, successful, lag            []int64
}

func (p *phase) record(s sample) {
	p.Outcomes[s.Outcome]++
	p.all = append(p.all, s.LatencyNS)
	if s.IntegrityError {
		p.IntegrityErrors++
	}
	if s.SentNS != 0 {
		p.Sent++
		p.lag = append(p.lag, s.DispatchNS)
	}
	if s.Outcome == "success" {
		p.successful = append(p.successful, s.LatencyNS)
	}
}

func percentiles(xs []int64) []float64 {
	if len(xs) == 0 {
		return nil
	}
	slices.Sort(xs)
	ms := make([]float64, 3)
	for i, p := range []int{50, 95, 99} {
		ms[i] = float64(xs[(p*len(xs)+99)/100-1]) / 1e6
	}
	return ms
}

func (p *phase) summarize() {
	p.Goodput = float64(len(p.successful)) / float64(p.Seconds)
	p.SuccessPercent = 100 * float64(len(p.successful)) / float64(p.Planned)
	p.AllMS = percentiles(p.all)
	p.SuccessMS = percentiles(p.successful)
	p.DispatchLagMS = percentiles(p.lag)
	p.LowerBound = p.Outcomes["unsent"]+p.Outcomes["no_response"] > 0
	p.Invalid = p.IntegrityErrors > 0 || p.Sent == p.Outcomes["no_response"] ||
		len(p.all) != p.Planned || p.Sent != p.Planned || len(p.DispatchLagMS) == 0 || p.DispatchLagMS[2] > 2
}

func parsePlan(plan string) ([]phase, error) {
	var phases []phase
	for _, part := range strings.Split(plan, ",") {
		rate, duration, ok := strings.Cut(part, "x")
		rps, err1 := strconv.Atoi(rate)
		seconds, err2 := strconv.Atoi(duration)
		if !ok || err1 != nil || err2 != nil || rps < 1 || rps > 100000 || seconds < 1 || seconds > 86400 {
			return nil, fmt.Errorf("invalid RPSxSECONDS: %q", part)
		}
		phases = append(phases, phase{RPS: rps, Seconds: seconds, Planned: rps * seconds, Outcomes: make(map[string]int)})
	}
	return phases, nil
}

func replay(ctx context.Context, rows []fixture, phases []phase, url string, seed uint64, models int, ch chan<- sample) {
	var wg sync.WaitGroup
	client := newClient(2048)
	defer client.CloseIdleConnections()
	defer close(ch)
	defer wg.Wait()
	order := rand.New(rand.NewPCG(seed, 42)).Perm(len(rows))
	next := 0
	base := time.Now()
	for k, p := range phases {
		for i := range p.Planned {
			at := base.Add(time.Duration(i) * time.Second / time.Duration(p.RPS))
			if delay := time.Until(at); delay > 0 {
				time.Sleep(delay)
			}
			if ctx.Err() != nil {
				return
			}
			row := order[next%len(order)]
			next++
			s := sample{ID: fmt.Sprintf("%d-%d", seed, next), ScheduledNS: at.UnixNano(), Row: row, Phase: k}
			wg.Go(func() {
				result := send(client, url, at, s, rows[row], models)
				select {
				case ch <- result:
				case <-ctx.Done():
				}
			})
		}
		base = base.Add(time.Duration(p.Seconds) * time.Second)
	}
	if delay := time.Until(base); delay > 0 {
		time.Sleep(delay)
	}
}

func run(args []string) (result error) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	url := fs.String("url", "http://127.0.0.1:8080/", "Go endpoint")
	data := fs.String("data", "", "fixture directory")
	out := fs.String("out", "", "fresh results directory")
	seed := fs.Uint64("seed", 101, "request order seed")
	models := fs.Int("models", 2, "expected model count")
	verify := fs.Bool("verify", false, "require exactly one full pass with every request successful")
	plan := fs.String("plan", "10x10", "comma-separated RPSxSECONDS phases")
	_ = fs.Parse(args)
	if *models != 1 && *models != 2 {
		return errors.New("models must be 1 or 2")
	}
	rows, err := readFixtures(*data)
	if err != nil {
		return err
	}
	phases, err := parsePlan(*plan)
	if err != nil {
		return err
	}
	if *verify && (len(phases) != 1 || phases[0].Planned != len(rows)) {
		return errors.New("verification requires one phase with exactly as many requests as reference rows")
	}
	if err := os.Mkdir(*out, 0700); err != nil {
		return fmt.Errorf("create output folder: %w", err)
	}
	file, err := os.Create(filepath.Join(*out, "requests.jsonl"))
	if err != nil {
		return fmt.Errorf("create raw log: %w", err)
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	buf := bufio.NewWriter(file)
	encoder := json.NewEncoder(buf)
	samples := make(chan sample, 1024)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go replay(ctx, rows, slices.Clone(phases), *url, *seed, *models, samples)
	for s := range samples {
		phases[s.Phase].record(s)
		if err := encoder.Encode(s); err != nil {
			return fmt.Errorf("write sample: %w", err)
		}
		if s.IntegrityError {
			cancel()
		}
	}
	if err := buf.Flush(); err != nil {
		return fmt.Errorf("flush raw log: %w", err)
	}
	invalid := false
	for i := range phases {
		phases[i].summarize()
		invalid = invalid || phases[i].Invalid
	}
	report, err := json.MarshalIndent(struct {
		Version string
		Seed    uint64
		Models  int
		Phases  []phase
	}{rows[0].Version, *seed, *models, phases}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode summary: %w", err)
	}
	fmt.Println(string(report))
	if err := os.WriteFile(filepath.Join(*out, "summary.json"), report, 0600); err != nil {
		return fmt.Errorf("write summary: %w", err)
	}
	if invalid {
		return errors.New("invalid trial or integrity failure, inspect summary")
	}
	if *verify && phases[0].Outcomes["success"] != len(rows) {
		return errors.New("reference replay incomplete, inspect summary")
	}
	return nil
}
