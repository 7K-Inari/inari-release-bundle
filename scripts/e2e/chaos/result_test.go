package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func resultJSON(phase, verdict, score string) []byte {
	return []byte(fmt.Sprintf(`{"metadata":{"name":"engine-result","namespace":"inari-e2e"},"status":{"experimentStatus":{"phase":%q,"verdict":%q,"probeSuccessPercentage":%s}}}`, phase, verdict, score))
}

func TestChaosResultStateMachine(t *testing.T) {
	for _, phase := range []string{"Completed", "Completed_With_Probe_Failure", "Stopped", "Error"} {
		result, err := parseChaosResult(resultJSON(phase, "Pass", `"100"`), "engine-result")
		if err != nil || !result.Terminal() {
			t.Fatalf("phase %s: terminal=%t err=%v", phase, result.Terminal(), err)
		}
	}
	result, err := parseChaosResult(resultJSON("Running", "Awaited", `"0"`), "engine-result")
	if err != nil || !result.Running() || result.Terminal() {
		t.Fatalf("running result=%+v err=%v", result, err)
	}
}

func TestNetworkDuringChecksWaitForEveryTargetInjection(t *testing.T) {
	result, err := parseChaosResult(resultJSON("Running", "Awaited", `"0"`), "engine-result")
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Definition: engineDefinition{Fault: "pod-network-latency"}, TargetPods: []string{"pod-a", "pod-b"}}
	if duringReady(result, engine) {
		t.Fatal("Litmus SOT Running state was mistaken for injection")
	}
	result.Metadata.Annotations = map[string]string{"pod/pod-a": "injected"}
	if duringReady(result, engine) {
		t.Fatal("partial target injection released the during checks")
	}
	result.Metadata.Annotations["pod/pod-b"] = "injected"
	if !duringReady(result, engine) {
		t.Fatal("complete target injection did not release the during checks")
	}
	engine.Definition.Fault = "pod-delete"
	result.Metadata.Annotations = nil
	if !duringReady(result, engine) {
		t.Fatal("pod-delete has no injection annotations and must retain its Running gate")
	}
}

func TestNetworkDuringChecksRejectInvalidTargetSets(t *testing.T) {
	for _, tt := range []struct {
		name        string
		targetPods  []string
		annotations map[string]string
	}{
		{name: "unexpected native target", targetPods: targetNames(lifecycleTargets()), annotations: map[string]string{"pod/nats-0": "injected", "pod/nats-1": "injected", "pod/nats-2": "injected", "pod/other": "injected"}},
		{name: "duplicate expected target", targetPods: []string{"nats-0", "nats-0", "nats-1", "nats-2"}, annotations: injectedAnnotations()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			engine := &Engine{Definition: engineDefinition{Fault: "pod-network-loss"}, TargetPods: tt.targetPods}
			result := nativeResult(t, "Running", "Awaited", "Awaited", tt.annotations, nil)
			if duringReady(result, engine) {
				t.Fatal("invalid native target set released during-fault checks")
			}
		})
	}
}

func TestChaosResultValidation(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
	}{
		{name: "wrong namespace", raw: []byte(`{"metadata":{"name":"engine-result","namespace":"inari-system"},"status":{}}`)},
		{name: "wrong name", raw: []byte(`{"metadata":{"name":"other","namespace":"inari-e2e"},"status":{}}`)},
		{name: "malformed", raw: []byte(`{`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseChaosResult(tt.raw, "engine-result"); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	for _, score := range []string{`""`, `"abc"`, `"-1"`, `"101"`, `null`} {
		result, err := parseChaosResult(resultJSON("Completed", "Pass", score), "engine-result")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := result.Score(); err == nil {
			t.Fatalf("score %s unexpectedly accepted", score)
		}
	}
	for _, score := range []string{`"100"`, `"99.5"`, `0`, `"0%"`} {
		result, err := parseChaosResult(resultJSON("Completed", "Pass", score), "engine-result")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := result.Score(); err != nil {
			t.Fatalf("score %s: %v", score, err)
		}
	}
}

func TestNativePassIsStrict(t *testing.T) {
	for _, tt := range []struct{ phase, verdict string }{{"Completed", "Fail"}, {"Completed_With_Probe_Failure", "Pass"}, {"Stopped", "Pass"}, {"Completed", "Awaited"}} {
		result, err := parseChaosResult(resultJSON(tt.phase, tt.verdict, `"100"`), "engine-result")
		if err != nil {
			t.Fatal(err)
		}
		if result.Passed() == nil {
			t.Fatalf("%s/%s unexpectedly passed", tt.phase, tt.verdict)
		}
	}
}

func nativeHistory(states map[string]string) []map[string]string {
	history := make([]map[string]string, 0, len(states))
	for pod, state := range states {
		history = append(history, map[string]string{"name": pod, "kind": "pod", "chaosStatus": state})
	}
	return history
}

func nativeResult(t *testing.T, phase, verdict, score string, annotations map[string]string, history []map[string]string) ChaosResult {
	t.Helper()
	document := map[string]any{
		"metadata": map[string]any{"name": "engine-result", "namespace": e2eNamespace, "annotations": annotations},
		"status": map[string]any{
			"experimentStatus": map[string]any{"phase": phase, "verdict": verdict, "probeSuccessPercentage": score},
			"history":          map[string]any{"targets": history},
		},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseChaosResult(raw, "engine-result")
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func lifecycleTargets() []TargetEvidence {
	return []TargetEvidence{
		{Pod: "nats-0", UID: "uid-0", Node: "k8s-worker-1", Container: "nats"},
		{Pod: "nats-1", UID: "uid-1", Node: "k8s-worker-2", Container: "nats"},
		{Pod: "nats-2", UID: "uid-2", Node: "k8s-worker-3", Container: "nats"},
	}
}

func injectedAnnotations() map[string]string {
	return map[string]string{"pod/nats-0": "injected", "pod/nats-1": "injected", "pod/nats-2": "injected"}
}

func revertedHistory() []map[string]string {
	return nativeHistory(map[string]string{"nats-0": "reverted", "nats-1": "reverted", "nats-2": "reverted"})
}

func lifecycleByPod(states []TargetLifecycle) map[string]TargetLifecycle {
	byPod := make(map[string]TargetLifecycle, len(states))
	for _, state := range states {
		byPod[state.Pod] = state
	}
	return byPod
}

func TestNetworkTargetLifecycle(t *testing.T) {
	tests := []struct {
		name         string
		running      map[string]string
		phase        string
		verdict      string
		score        string
		history      []map[string]string
		wantPod      string
		wantState    string
		wantInjected bool
		wantReverted bool
		wantErr      string
	}{
		{
			name: "not injected", running: map[string]string{"pod/nats-0": "targeted", "pod/nats-1": "injected", "pod/nats-2": "injected"},
			phase: "Completed", verdict: "Pass", score: "100", history: revertedHistory(), wantPod: "nats-0", wantState: "not-injected", wantReverted: true, wantErr: "not-injected",
		},
		{
			name: "injection error", running: map[string]string{"pod/nats-1": "injected", "pod/nats-2": "injected"},
			phase: "Error", verdict: "Error", score: "0", history: nativeHistory(map[string]string{"nats-0": "targeted", "nats-1": "reverted", "nats-2": "reverted"}),
			wantPod: "nats-0", wantState: "injection-error", wantErr: "injection-error",
		},
		{
			name: "revert error", running: injectedAnnotations(), phase: "Error", verdict: "Error", score: "0",
			history: nativeHistory(map[string]string{"nats-0": "injected", "nats-1": "reverted", "nats-2": "reverted"}),
			wantPod: "nats-0", wantState: "revert-error", wantInjected: true, wantErr: "revert-error",
		},
		{
			name: "missing terminal target", running: injectedAnnotations(), phase: "Completed", verdict: "Pass", score: "100",
			history: nativeHistory(map[string]string{"nats-0": "reverted", "nats-1": "reverted"}), wantPod: "nats-2", wantState: "revert-error", wantInjected: true, wantErr: "revert-error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			running := nativeResult(t, "Running", "Awaited", "Awaited", tt.running, nil)
			terminal := nativeResult(t, tt.phase, tt.verdict, tt.score, nil, tt.history)
			states, err := networkTargetLifecycle(running, terminal, lifecycleTargets())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error=%v, want substring %q", err, tt.wantErr)
			}
			state := lifecycleByPod(states)[tt.wantPod]
			if state.State != tt.wantState || state.Injected != tt.wantInjected || state.Reverted != tt.wantReverted {
				t.Fatalf("state=%+v, want state=%s injected=%t reverted=%t", state, tt.wantState, tt.wantInjected, tt.wantReverted)
			}
		})
	}

	t.Run("complete on every worker", func(t *testing.T) {
		running := nativeResult(t, "Running", "Awaited", "Awaited", injectedAnnotations(), nil)
		terminal := nativeResult(t, "Completed", "Pass", "100", nil, revertedHistory())
		states, err := networkTargetLifecycle(running, terminal, lifecycleTargets())
		if err != nil {
			t.Fatal(err)
		}
		for pod, state := range lifecycleByPod(states) {
			if state.State != "complete" || !state.Injected || !state.Reverted {
				t.Errorf("%s state=%+v, want complete", pod, state)
			}
		}
	})

	t.Run("terminal annotations are a fallback", func(t *testing.T) {
		running := nativeResult(t, "Running", "Awaited", "Awaited", injectedAnnotations(), nil)
		terminal := nativeResult(t, "Completed", "Pass", "100", map[string]string{"pod/nats-0": "reverted", "pod/nats-1": "reverted", "pod/nats-2": "reverted"}, nil)
		if _, err := networkTargetLifecycle(running, terminal, lifecycleTargets()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestNetworkTargetSetRejectsDuplicateAndExtraPods(t *testing.T) {
	running := nativeResult(t, "Running", "Awaited", "Awaited", injectedAnnotations(), nil)
	for _, tt := range []struct {
		name    string
		history []map[string]string
		want    string
	}{
		{name: "duplicate", history: append(revertedHistory(), map[string]string{"name": "nats-0", "kind": "pod", "chaosStatus": "injected"}), want: "duplicate"},
		{name: "whitespace duplicate", history: append(revertedHistory(), map[string]string{"name": " nats-0 ", "kind": "pod", "chaosStatus": "reverted"}), want: "duplicate"},
		{name: "extra", history: append(revertedHistory(), map[string]string{"name": "other", "kind": "pod", "chaosStatus": "reverted"}), want: "unexpected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			terminal := nativeResult(t, "Completed", "Pass", "100", nil, tt.history)
			if _, err := networkTargetLifecycle(running, terminal, lifecycleTargets()); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestNetworkDuringChecksReadHistoryTargets(t *testing.T) {
	engine := &Engine{Definition: engineDefinition{Fault: "pod-network-loss"}, TargetPods: targetNames(lifecycleTargets())}
	result := nativeResult(t, "Running", "Awaited", "Awaited", nil, nativeHistory(map[string]string{"nats-0": "injected", "nats-1": "injected", "nats-2": "injected"}))
	if !duringReady(result, engine) {
		t.Fatal("native history proving every target injected did not release during checks")
	}
}

func TestPositiveNetworkScore(t *testing.T) {
	for _, score := range []string{"0", "99.5", "0%"} {
		result := nativeResult(t, "Completed", "Pass", score, nil, nil)
		if err := result.RequireFullScore(); err == nil {
			t.Fatalf("score %s unexpectedly accepted as complete", score)
		}
	}
	for _, score := range []string{"100", "100.0", "100%"} {
		result := nativeResult(t, "Completed", "Pass", score, nil, nil)
		if err := result.RequireFullScore(); err != nil {
			t.Fatalf("score %s rejected: %v", score, err)
		}
	}
}
