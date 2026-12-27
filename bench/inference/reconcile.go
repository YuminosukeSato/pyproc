package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type replayIssue struct {
	ID, Stage, Failure string
	ResponseID         string `json:",omitempty"`
}

type replayReport struct {
	Planned, Recorded, Sent, Completed int
	InvalidPhases                      []int
	Issues                             []replayIssue
}

func (report *replayReport) checkResponse(sample requestSample) {
	issue := replayIssue{ID: sample.ID, Stage: "response", Failure: sample.Failure}
	if sample.Stage != "" {
		issue.Stage = sample.Stage
	}
	if sample.SentNS != 0 {
		report.Sent++
	}
	if sample.CompletedNS != 0 {
		report.Completed++
	}
	switch {
	case sample.Outcome == "unsent" || sample.SentNS == 0:
		issue.Stage = "dispatch"
		if issue.Failure == "" {
			issue.Failure = "unsent"
		}
	case sample.Outcome == "no_response" || sample.CompletedNS == 0:
		if issue.Failure == "" {
			issue.Failure = "missing_completion"
		}
	case sample.ResponseID != "" && sample.ResponseID != sample.ID:
		issue.Failure, issue.ResponseID = "id_mismatch", sample.ResponseID
	case sample.IntegrityError || sample.Outcome == "wrong":
		if issue.Failure == "" {
			issue.Failure = "integrity"
		}
	case sample.Outcome == "success", sample.Outcome == "late", sample.Outcome == "http_failure", sample.Outcome == "fallback":
		return // A complete response can still miss the performance target.
	case sample.Outcome == "partial":
		issue.Failure = "partial"
	default:
		issue.Failure = "unknown_outcome"
	}
	report.Issues = append(report.Issues, issue)
}

// The scheduler numbers requests across phases. A missing row means there is no
// dispatch evidence, even if a duplicate happened to preserve the total count.
func reconcileRequests(seed uint64, phases []loadPhase, log io.Reader) (replayReport, error) {
	var report replayReport
	for i, phase := range phases {
		if phase.Planned < 1 || phase.Planned != phase.RPS*phase.Seconds {
			return report, fmt.Errorf("invalid schedule for phase %d", i)
		}
		report.Planned += phase.Planned
		if phase.Invalid {
			report.InvalidPhases = append(report.InvalidPhases, i)
		}
	}
	if report.Planned < 1 {
		return report, errors.New("no scheduled requests")
	}

	prefix := strconv.FormatUint(seed, 10) + "-"
	seen := make(map[string]int)
	responses := make(map[string]bool)
	scanner := bufio.NewScanner(log)
	for line := 1; scanner.Scan(); line++ {
		var sample requestSample
		if err := json.Unmarshal(scanner.Bytes(), &sample); err != nil {
			report.Issues = append(report.Issues, replayIssue{Stage: "log", Failure: fmt.Sprintf("invalid_record_line_%d", line)})
			continue
		}
		report.Recorded++
		if _, exists := seen[sample.ID]; exists {
			report.Issues = append(report.Issues, replayIssue{ID: sample.ID, Stage: "schedule", Failure: "duplicate_id"})
		} else {
			seen[sample.ID] = sample.Phase
			index, err := strconv.Atoi(strings.TrimPrefix(sample.ID, prefix))
			if err != nil || index < 1 || index > report.Planned || sample.ID != prefix+strconv.Itoa(index) {
				report.Issues = append(report.Issues, replayIssue{ID: sample.ID, Stage: "schedule", Failure: "unexpected_id"})
			}
		}
		if sample.ResponseID != "" {
			if responses[sample.ResponseID] {
				report.Issues = append(report.Issues, replayIssue{ID: sample.ID, Stage: "response", Failure: "duplicate_id", ResponseID: sample.ResponseID})
			}
			responses[sample.ResponseID] = true
		}
		report.checkResponse(sample)
	}
	if err := scanner.Err(); err != nil {
		return report, fmt.Errorf("scan request log: %w", err)
	}
	index := 0
	for i, phase := range phases {
		for range phase.Planned {
			index++
			id := prefix + strconv.Itoa(index)
			if recorded, found := seen[id]; !found {
				report.Issues = append(report.Issues, replayIssue{ID: id, Stage: "schedule", Failure: "missing_record"})
			} else if recorded != i {
				report.Issues = append(report.Issues, replayIssue{ID: id, Stage: "schedule", Failure: "wrong_phase"})
			}
		}
	}
	return report, nil
}

func reconcileReplay(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	dir := flags.String("dir", "", "existing trial directory")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse reconcile options: %w", err)
	}
	if *dir == "" {
		return errors.New("reconcile needs -dir")
	}
	summaryJSON, err := os.ReadFile(filepath.Join(*dir, "summary.json"))
	if err != nil {
		return fmt.Errorf("read summary: %w", err)
	}
	var summary struct {
		Seed   *uint64
		Phases []loadPhase
	}
	if err := json.Unmarshal(summaryJSON, &summary); err != nil {
		return fmt.Errorf("decode summary: %w", err)
	}
	if summary.Seed == nil {
		return errors.New("summary missing seed")
	}
	log, err := os.Open(filepath.Join(*dir, "requests.jsonl"))
	if err != nil {
		return fmt.Errorf("open request log: %w", err)
	}
	defer closeAndLogError(log)
	report, err := reconcileRequests(*summary.Seed, summary.Phases, log)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return fmt.Errorf("write reconciliation: %w", err)
	}
	if len(report.Issues) != 0 || len(report.InvalidPhases) != 0 {
		return errors.New("incomplete or invalid replay, inspect reconciliation")
	}
	return nil
}
