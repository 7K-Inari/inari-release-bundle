package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ChaosResult models the native fields without depending on a moving Go CRD
// module. Unknown fields remain available in the archived raw JSON.
type NativeTarget struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	ChaosStatus string `json:"chaosStatus"`
}

type TargetLifecycle struct {
	Pod      string `json:"pod"`
	Node     string `json:"node"`
	Injected bool   `json:"injected"`
	Reverted bool   `json:"reverted"`
	State    string `json:"state"`
}

type ChaosResult struct {
	Metadata struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Status struct {
		ExperimentStatus struct {
			Phase                  string          `json:"phase"`
			Verdict                string          `json:"verdict"`
			ProbeSuccessPercentage json.RawMessage `json:"probeSuccessPercentage"`
			FailStep               string          `json:"failStep"`
		} `json:"experimentStatus"`
		History *struct {
			Targets []NativeTarget `json:"targets"`
		} `json:"history"`
	} `json:"status"`
}

func parseChaosResult(raw []byte, wantName string) (ChaosResult, error) {
	var result ChaosResult
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&result); err != nil {
		return result, fmt.Errorf("decode ChaosResult: %w", err)
	}
	if result.Metadata.Name != wantName {
		return result, fmt.Errorf("ChaosResult name=%q, want %q", result.Metadata.Name, wantName)
	}
	if result.Metadata.Namespace != e2eNamespace {
		return result, fmt.Errorf("ChaosResult namespace=%q, want %q", result.Metadata.Namespace, e2eNamespace)
	}
	return result, nil
}

func (r ChaosResult) Phase() string   { return r.Status.ExperimentStatus.Phase }
func (r ChaosResult) Verdict() string { return r.Status.ExperimentStatus.Verdict }

func (r ChaosResult) Terminal() bool {
	switch r.Phase() {
	case "Completed", "Completed_With_Probe_Failure", "Stopped", "Error":
		return true
	default:
		return false
	}
}

func (r ChaosResult) Running() bool {
	return r.Phase() == "Running"
}

func nativeTargetStatuses(result ChaosResult) (map[string]string, error) {
	statuses := map[string]string{}
	var errs []error
	add := func(pod, state, source string) {
		pod = strings.TrimSpace(pod)
		state = strings.ToLower(strings.TrimSpace(state))
		if pod == "" {
			errs = append(errs, fmt.Errorf("%s native target has an empty pod name", source))
			return
		}
		switch state {
		case "targeted", "injected", "reverted":
		default:
			errs = append(errs, fmt.Errorf("%s native target %q has unknown state %q", source, pod, state))
			return
		}
		if previous, exists := statuses[pod]; exists {
			if previous != state {
				errs = append(errs, fmt.Errorf("duplicate native target %q has conflicting states %q and %q", pod, previous, state))
			}
			return
		}
		statuses[pod] = state
	}
	for key, state := range result.Metadata.Annotations {
		if strings.HasPrefix(key, "pod/") {
			add(strings.TrimPrefix(key, "pod/"), state, "annotation")
		}
	}
	if result.Status.History != nil {
		seenHistory := map[string]bool{}
		for _, target := range result.Status.History.Targets {
			if target.Kind != "" && !strings.EqualFold(target.Kind, "pod") {
				continue
			}
			name := strings.TrimSpace(target.Name)
			if seenHistory[name] {
				errs = append(errs, fmt.Errorf("duplicate native target %q in history", name))
				continue
			}
			seenHistory[name] = true
			add(name, target.ChaosStatus, "history")
		}
	}
	return statuses, errors.Join(errs...)
}

// duringReady prevents Litmus's start-of-test Running phase from releasing
// network assertions before every snapshotted target is actually injected.
func duringReady(result ChaosResult, engine *Engine) bool {
	if !result.Running() {
		return false
	}
	switch engine.Definition.Fault {
	case "pod-network-latency", "pod-network-loss":
		if len(engine.TargetPods) == 0 {
			return false
		}
		statuses, err := nativeTargetStatuses(result)
		if err != nil || len(statuses) != len(engine.TargetPods) {
			return false
		}
		seen := map[string]bool{}
		for _, pod := range engine.TargetPods {
			if seen[pod] || statuses[pod] != "injected" {
				return false
			}
			seen[pod] = true
		}
	}
	return true
}

func networkTargetLifecycle(running, terminal ChaosResult, targets []TargetEvidence) ([]TargetLifecycle, error) {
	states := make([]TargetLifecycle, 0, len(targets))
	var errs []error
	if !running.Running() {
		errs = append(errs, fmt.Errorf("injection snapshot phase=%q, want Running", running.Phase()))
	}
	if !terminal.Terminal() {
		errs = append(errs, fmt.Errorf("terminal snapshot phase=%q is not terminal", terminal.Phase()))
	}
	runningStatuses, runningErr := nativeTargetStatuses(running)
	terminalStatuses, terminalErr := nativeTargetStatuses(terminal)
	if runningErr != nil {
		errs = append(errs, runningErr)
	}
	if terminalErr != nil {
		errs = append(errs, terminalErr)
	}
	expected := map[string]bool{}
	for _, target := range targets {
		if expected[target.Pod] {
			errs = append(errs, fmt.Errorf("duplicate snapshotted target %q", target.Pod))
		}
		expected[target.Pod] = true
	}
	for source, statuses := range map[string]map[string]string{"injection": runningStatuses, "terminal": terminalStatuses} {
		for pod := range statuses {
			if !expected[pod] {
				errs = append(errs, fmt.Errorf("unexpected native target pod %q in %s snapshot", pod, source))
			}
		}
	}
	for _, target := range targets {
		state := TargetLifecycle{Pod: target.Pod, Node: target.Node}
		state.Injected = runningStatuses[target.Pod] == "injected"
		state.Reverted = terminalStatuses[target.Pod] == "reverted"
		switch {
		case state.Injected && state.Reverted:
			state.State = "complete"
		case state.Injected:
			state.State = "revert-error"
		case terminal.Phase() == "Error" || terminal.Verdict() == "Error":
			state.State = "injection-error"
		default:
			state.State = "not-injected"
		}
		states = append(states, state)
		if state.State != "complete" {
			errs = append(errs, fmt.Errorf("target %s@%s state=%s injected=%t reverted=%t", state.Pod, state.Node, state.State, state.Injected, state.Reverted))
		}
	}
	return states, errors.Join(errs...)
}

func (r ChaosResult) RequireFullScore() error {
	score, err := r.Score()
	if err != nil {
		return err
	}
	value, err := strconv.ParseFloat(score, 64)
	if err != nil {
		return fmt.Errorf("probeSuccessPercentage: %w", err)
	}
	if value != 100 {
		return fmt.Errorf("probeSuccessPercentage=%s%%, want 100%%", score)
	}
	return nil
}

func (r ChaosResult) Score() (string, error) {
	raw := r.Status.ExperimentStatus.ProbeSuccessPercentage
	if len(raw) == 0 || string(raw) == "null" {
		return "", fmt.Errorf("probeSuccessPercentage is missing")
	}
	var text string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", fmt.Errorf("probeSuccessPercentage: %w", err)
		}
	} else {
		text = string(raw)
	}
	text = strings.TrimSuffix(strings.TrimSpace(text), "%")
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || value < 0 || value > 100 {
		return "", fmt.Errorf("probeSuccessPercentage must be numeric in [0,100], got %q", text)
	}
	return text, nil
}

func (r ChaosResult) Passed() error {
	if r.Phase() != "Completed" {
		return fmt.Errorf("native phase=%q, want Completed (failStep=%q)", r.Phase(), r.Status.ExperimentStatus.FailStep)
	}
	if r.Verdict() != "Pass" {
		return fmt.Errorf("native verdict=%q, want Pass (failStep=%q)", r.Verdict(), r.Status.ExperimentStatus.FailStep)
	}
	return nil
}

func (r ChaosResult) FailedAsExpected() bool {
	return r.Terminal() && (r.Verdict() == "Fail" || r.Phase() == "Completed_With_Probe_Failure" || r.Phase() == "Error")
}
