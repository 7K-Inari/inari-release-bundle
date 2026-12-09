package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenderEveryEngineIsPinnedAndNamespaced(t *testing.T) {
	env := validEnv()
	cfg, err := loadConfig(getenvFor(env))
	if err != nil {
		t.Fatal(err)
	}
	for key, def := range engineRegistry {
		t.Run(key, func(t *testing.T) {
			engine, err := renderEngine(cfg, key, []string{"pod-a", "pod-b"})
			if err != nil {
				t.Fatal(err)
			}
			for _, manifest := range [][]byte{engine.Manifest, engine.Experiment} {
				text := string(manifest)
				if !strings.Contains(text, "namespace: inari-e2e") {
					t.Fatalf("missing e2e namespace:\n%s", text)
				}
				for _, forbidden := range []string{"inari-system", "kind: ClusterRole", "gaiadocker/iproute2\n", "go-runner:latest"} {
					if strings.Contains(text, forbidden) {
						t.Fatalf("forbidden %q:\n%s", forbidden, text)
					}
				}
			}
			if !strings.Contains(string(engine.Manifest), "e2e-123e4567-"+key) || !strings.Contains(string(engine.Manifest), "pod-a,pod-b") {
				t.Fatalf("run-scoped names/targets missing:\n%s", engine.Manifest)
			}
			if len(engine.ResultName) > 63 {
				t.Fatalf("result name exceeds runner/job-safe length: %s", engine.ResultName)
			}
			if def.Fault == "pod-network-latency" || def.Fault == "pod-network-loss" {
				if !strings.Contains(string(engine.Experiment), "gaiadocker/iproute2@sha256:d0cd5819fbeaf2e7501dcb223bb5bad4fda7c1e76ff9877baba6e559c70b6d1e") {
					t.Fatal("network helper digest is not pinned")
				}
				for _, manifest := range [][]byte{engine.Manifest, engine.Experiment} {
					if !strings.Contains(string(manifest), `{name: SOCKET_PATH, value: "/run/k3s/containerd/containerd.sock"}`) {
						t.Fatalf("network fault does not use the RKE2 CRI socket:\n%s", manifest)
					}
				}
			}
			if !strings.Contains(string(engine.Experiment), "go-runner:3.31.0") {
				t.Fatal("fault image is not pinned to 3.31.0")
			}
		})
	}
}

func TestManifestNamespaceGuardFailsClosed(t *testing.T) {
	for _, value := range []string{"inari-system", "default", "litmus"} {
		manifest := []byte("metadata:\n  namespace: " + value + "\n")
		if err := validateManifestNamespace(manifest); err == nil {
			t.Fatalf("namespace %s accepted", value)
		}
	}
	if err := validateManifestNamespace([]byte("metadata: {}\n")); err == nil {
		t.Fatal("manifest without namespace accepted")
	}
}

func TestOpenFGATimeoutHasBoundedFault(t *testing.T) {
	cfg, err := loadConfig(getenvFor(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := renderEngine(cfg, "openfga-timeout", []string{"server-0"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(engine.Manifest)
	for _, want := range []string{`name: NETWORK_LATENCY, value: "90000"`, `name: TOTAL_CHAOS_DURATION, value: "120"`, "mode: EOT", "openfga.inari-e2e.svc.cluster.local"} {
		if !strings.Contains(text, want) {
			t.Fatalf("timeout engine missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "mode: Continuous") {
		t.Fatal("expected timeout window must not require a continuous native pass")
	}
}

func TestServerPodDeleteIsSingleShot(t *testing.T) {
	cfg, err := loadConfig(getenvFor(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := renderEngine(cfg, "server-pod-delete", []string{"server-0"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(engine.Manifest)
	// Litmus repeats pod-delete while elapsed seconds are below the total
	// duration. A 120s interval after the first delete guarantees one iteration
	// while retaining the native and browser observation window.
	for _, want := range []string{`name: TOTAL_CHAOS_DURATION, value: "1"`, `name: CHAOS_INTERVAL, value: "120"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("single-shot server engine missing %q:\n%s", want, text)
		}
	}
}

type recordedCommand struct {
	name string
	args []string
}

type fakeRunnerStep struct {
	output string
	err    error
}

type fakeRunner struct {
	commands  []recordedCommand
	output    string
	responses map[string]string
	err       error
	steps     []fakeRunnerStep
}

func (f *fakeRunner) Run(_ context.Context, _ string, _ []string, _ []byte, name string, args ...string) (string, error) {
	f.commands = append(f.commands, recordedCommand{name: name, args: append([]string(nil), args...)})
	if len(f.steps) > 0 {
		step := f.steps[0]
		f.steps = f.steps[1:]
		return step.output, step.err
	}
	joined := strings.Join(args, " ")
	for match, output := range f.responses {
		if strings.Contains(joined, match) {
			return output, f.err
		}
	}
	return f.output, f.err
}

func TestCleanupUsesExactNamesOnly(t *testing.T) {
	runner := &fakeRunner{output: `{"status":{"experiments":[{"runnerPod":"runner-1","experimentPod":"experiment-1","jobName":"job-1"}]}}`}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{Name: "engine-1", ExperimentName: "experiment-def-1", ResultName: "result-1", Applied: true, ExperimentApplied: true}
	if err := CleanupEngine(context.Background(), kube, engine); err != nil {
		t.Fatal(err)
	}
	var deletes []string
	for _, command := range runner.commands {
		joined := strings.Join(command.args, " ")
		if strings.Contains(joined, "delete") {
			deletes = append(deletes, joined)
			if strings.Contains(joined, " -l ") || strings.Contains(joined, "--all") {
				t.Fatalf("broad deletion: %s", joined)
			}
		}
	}
	for _, name := range []string{"engine-1", "result-1", "experiment-def-1", "runner-1", "experiment-1", "job-1"} {
		found := false
		for _, command := range deletes {
			if strings.Contains(command, name) {
				found = true
			}
		}
		if !found {
			t.Errorf("no exact delete for %s: %v", name, deletes)
		}
	}
}

func TestEmptyTargetsNeverRender(t *testing.T) {
	cfg, err := loadConfig(getenvFor(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderEngine(cfg, "keycloak-latency", nil); err == nil {
		t.Fatal("empty target snapshot accepted")
	}
}

func TestWaitForInjectionReturnsTerminalEvidence(t *testing.T) {
	raw := resultJSON("Error", "Error", `"0"`)
	runner := &fakeRunner{output: string(raw)}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{
		Definition: engineDefinition{Fault: "pod-network-loss"},
		ResultName: "engine-result",
		TargetPods: []string{"pod-a"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, err := waitForResult(ctx, kube, engine, false)
	if err == nil || !strings.Contains(err.Error(), "before the injection gate") {
		t.Fatalf("error=%v, want terminal injection failure", err)
	}
	if string(got) != string(raw) {
		t.Fatalf("raw result=%s, want terminal evidence %s", got, raw)
	}
}

func TestWaitForInjectionRetainsPartialRunningEvidence(t *testing.T) {
	running := nativeResult(t, "Running", "Awaited", "Awaited", map[string]string{"pod/pod-a": "targeted"}, nil)
	raw, err := json.Marshal(running)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{output: string(raw)}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{
		Definition: engineDefinition{Fault: "pod-network-loss"},
		ResultName: "engine-result",
		TargetPods: []string{"pod-a"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := waitForResult(ctx, kube, engine, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v, want polling deadline", err)
	}
	if string(engine.RunningResult) != string(raw) {
		t.Fatalf("cached running result=%s, want %s", engine.RunningResult, raw)
	}
}

func TestCacheInjectionSnapshotSeparatesTerminalEvidence(t *testing.T) {
	runningRaw := []byte(`{"metadata":{"name":"engine-result","namespace":"inari-e2e"},"status":{"experimentStatus":{"phase":"Running"}}}`)
	terminalRaw := resultJSON("Error", "Error", `"0"`)
	engine := &Engine{ResultName: "engine-result", RunningResult: runningRaw}
	cacheInjectionSnapshot(engine, terminalRaw)
	if string(engine.RunningResult) != string(runningRaw) {
		t.Fatalf("running evidence was overwritten: %s", engine.RunningResult)
	}
	if string(engine.RawResult) != string(terminalRaw) {
		t.Fatalf("terminal evidence=%s, want %s", engine.RawResult, terminalRaw)
	}
}

func TestTerminalInjectionFailureArchivesRunningAndTerminalEvidence(t *testing.T) {
	running := nativeResult(t, "Running", "Awaited", "Awaited", map[string]string{
		"pod/nats-0": "targeted", "pod/nats-1": "injected", "pod/nats-2": "injected",
	}, nil)
	terminal := nativeResult(t, "Error", "Error", "0", nil, nativeHistory(map[string]string{
		"nats-0": "targeted", "nats-1": "reverted", "nats-2": "reverted",
	}))
	runningRaw, err := json.Marshal(running)
	if err != nil {
		t.Fatal(err)
	}
	terminalRaw, err := json.Marshal(terminal)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{
		steps: []fakeRunnerStep{{output: string(runningRaw)}, {output: string(terminalRaw)}},
		responses: map[string]string{
			"get chaosengine": `{"status":{}}`,
			"get pods":        helperPodsJSON,
			"logs":            "runner/helper logs",
		},
	}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{
		Definition: engineDefinition{Key: "nats-outage", Fault: "pod-network-loss"},
		Name:       "engine-1",
		ResultName: "engine-result",
		TargetPods: targetNames(lifecycleTargets()),
		Targets:    lifecycleTargets(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	got, err := waitForResult(ctx, kube, engine, false)
	if err == nil || !strings.Contains(err.Error(), "before the injection gate") || string(got) != string(terminalRaw) {
		t.Fatalf("terminal result=%s error=%v", got, err)
	}
	cacheInjectionSnapshot(engine, got)
	if string(engine.RunningResult) != string(runningRaw) || string(engine.RawResult) != string(terminalRaw) {
		t.Fatalf("cached running=%s terminal=%s", engine.RunningResult, engine.RawResult)
	}
	dir := t.TempDir()
	helpers, err := archiveEngine(ctx, kube, engine, dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{
		"nats-outage-running.json": runningRaw,
		"nats-outage.json":         terminalRaw,
	} {
		raw, err := os.ReadFile(filepath.Join(dir, "results", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != string(want) {
			t.Fatalf("archived %s=%s, want %s", name, raw, want)
		}
	}
	report := &Report{Scenario: "nats-outage"}
	recordHelperCoverage(report, engine, helpers)
	recordNetworkLifecycle(report, engine, dir)
	if !report.Failed() {
		t.Fatal("partial terminal injection failure was not retained as a report failure")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "lifecycle-nats-outage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var states []TargetLifecycle
	if err := json.Unmarshal(raw, &states); err != nil {
		t.Fatal(err)
	}
	byPod := lifecycleByPod(states)
	if byPod["nats-0"].State != "injection-error" || byPod["nats-1"].State != "complete" || byPod["nats-2"].State != "complete" {
		t.Fatalf("unexpected lifecycle evidence: %s", raw)
	}
}

func TestNetworkLifecycleFailureStillWritesPerTargetEvidence(t *testing.T) {
	running := nativeResult(t, "Running", "Awaited", "Awaited", map[string]string{
		"pod/nats-0": "targeted", "pod/nats-1": "injected", "pod/nats-2": "injected",
	}, nil)
	terminal := nativeResult(t, "Error", "Error", "0", nil, nativeHistory(map[string]string{
		"nats-0": "targeted", "nats-1": "reverted", "nats-2": "reverted",
	}))
	runningRaw, err := json.Marshal(running)
	if err != nil {
		t.Fatal(err)
	}
	terminalRaw, err := json.Marshal(terminal)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{
		Definition:    engineDefinition{Key: "nats-outage", Fault: "pod-network-loss"},
		ResultName:    "engine-result",
		Targets:       lifecycleTargets(),
		RunningResult: runningRaw,
		RawResult:     terminalRaw,
	}
	report := &Report{Scenario: "nats-outage"}
	dir := t.TempDir()
	recordNetworkLifecycle(report, engine, dir)
	if !report.Failed() {
		t.Fatal("terminal injection failure did not produce a failed lifecycle check")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "lifecycle-nats-outage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var states []TargetLifecycle
	if err := json.Unmarshal(raw, &states); err != nil {
		t.Fatal(err)
	}
	byPod := lifecycleByPod(states)
	if len(states) != 3 || byPod["nats-0"].State != "injection-error" || byPod["nats-1"].State != "complete" || byPod["nats-2"].State != "complete" {
		t.Fatalf("unexpected failure-path lifecycle evidence: %s", raw)
	}
}

func evidencePod(name, uid, node string) Pod {
	pod := Pod{}
	pod.Metadata.Name = name
	pod.Metadata.Namespace = e2eNamespace
	pod.Metadata.UID = uid
	pod.Spec.NodeName = node
	pod.Spec.Containers = []Container{{Name: "nats"}}
	pod.Status.Phase = "Running"
	pod.Status.Conditions = []Condition{{Type: "Ready", Status: "True"}}
	return pod
}

func TestNetworkTargetEvidence(t *testing.T) {
	pods := []Pod{
		evidencePod("nats-2", "uid-2", "k8s-worker-3"),
		evidencePod("nats-0", "uid-0", "k8s-worker-1"),
		evidencePod("nats-1", "uid-1", "k8s-worker-2"),
	}
	targets, err := readyTargetEvidence(pods, "nats")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 {
		t.Fatalf("target count=%d, want 3", len(targets))
	}
	for i, want := range []TargetEvidence{
		{Pod: "nats-0", UID: "uid-0", Node: "k8s-worker-1", Container: "nats"},
		{Pod: "nats-1", UID: "uid-1", Node: "k8s-worker-2", Container: "nats"},
		{Pod: "nats-2", UID: "uid-2", Node: "k8s-worker-3", Container: "nats"},
	} {
		if targets[i] != want {
			t.Errorf("target[%d]=%+v, want %+v", i, targets[i], want)
		}
	}

	for _, tt := range []struct {
		name   string
		mutate func(*Pod)
		want   string
	}{
		{name: "missing UID", mutate: func(p *Pod) { p.Metadata.UID = "" }, want: "UID"},
		{name: "missing node", mutate: func(p *Pod) { p.Spec.NodeName = "" }, want: "node"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pod := evidencePod("nats-0", "uid-0", "k8s-worker-1")
			tt.mutate(&pod)
			if _, err := readyTargetEvidence([]Pod{pod}, "nats"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestTargetRecoveryReconciliation(t *testing.T) {
	expected := lifecycleTargets()
	pods := []Pod{
		evidencePod("nats-0", "uid-0", "k8s-worker-1"),
		evidencePod("nats-1", "uid-1", "k8s-worker-2"),
		evidencePod("nats-2", "uid-2", "k8s-worker-3"),
	}
	if err := reconcileTargetSnapshot(pods, expected); err != nil {
		t.Fatalf("unchanged Ready targets rejected: %v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func([]Pod) []Pod
		want   string
	}{
		{name: "missing", mutate: func(p []Pod) []Pod { return p[:2] }, want: "count"},
		{name: "not ready", mutate: func(p []Pod) []Pod { p[0].Status.Phase = "Pending"; return p }, want: "Ready"},
		{name: "replaced", mutate: func(p []Pod) []Pod { p[0].Metadata.UID = "new-uid"; return p }, want: "UID"},
		{name: "moved", mutate: func(p []Pod) []Pod { p[0].Spec.NodeName = "k8s-worker-2"; return p }, want: "node"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			copyOfPods := append([]Pod(nil), pods...)
			if err := reconcileTargetSnapshot(tt.mutate(copyOfPods), expected); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestNetworkTargetCoverage(t *testing.T) {
	valid := []TargetEvidence{
		{Pod: "nats-0", UID: "uid-0", Node: "k8s-worker-1", Container: "nats"},
		{Pod: "nats-1", UID: "uid-1", Node: "k8s-worker-2", Container: "nats"},
		{Pod: "nats-2", UID: "uid-2", Node: "k8s-worker-3", Container: "nats"},
	}
	if err := validateTargetCoverage("nats-outage", valid); err != nil {
		t.Fatalf("valid three-worker snapshot rejected: %v", err)
	}
	for _, tt := range []struct {
		name    string
		targets []TargetEvidence
		want    string
	}{
		{name: "missing worker", targets: valid[:2], want: "worker"},
		{name: "duplicate worker", targets: []TargetEvidence{valid[0], valid[0], valid[2]}, want: "duplicate"},
		{name: "unexpected worker", targets: []TargetEvidence{valid[0], valid[1], {Pod: "nats-2", UID: "uid-2", Node: "other", Container: "nats"}}, want: "worker"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateTargetCoverage("nats-outage", tt.targets); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}
	if err := validateTargetCoverage("keycloak-latency", valid[:2]); err != nil {
		t.Fatalf("non-NATS scenario unexpectedly requires three workers: %v", err)
	}
}

const helperPodsJSON = `{
  "items": [
    {
      "metadata": {"name": "helper-0", "uid": "helper-uid-0", "labels": {"app": "loss-helper-a"}},
      "spec": {
        "nodeName": "k8s-worker-1",
        "volumes": [{"name": "cri-socket", "hostPath": {"path": "/run/k3s/containerd/containerd.sock"}}, {"name": "credentials", "secret": {"secretName": "do-not-archive-secret"}}],
        "containers": [{
          "name": "loss", "image": "go-runner:3.31.0",
          "env": [
            {"name": "TARGETS", "value": "nats-0:inari-e2e:nats:false"},
            {"name": "CONTAINER_RUNTIME", "value": "containerd"},
            {"name": "SOCKET_PATH", "value": "/run/k3s/containerd/containerd.sock"},
            {"name": "PASSWORD", "value": "do-not-archive", "valueFrom": {"secretKeyRef": {"name": "do-not-archive-secret", "key": "token"}}}
          ],
          "volumeMounts": [{"name": "cri-socket", "mountPath": "/run/k3s/containerd/containerd.sock"}]
        }]
      },
      "status": {
        "phase": "Running",
        "conditions": [{"type": "Ready", "status": "True"}],
        "containerStatuses": [{"name": "loss", "image": "go-runner:3.31.0", "imageID": "sha256:helper-0", "state": {"running": {"startedAt": "2026-11-13T14:00:00Z"}}}]
      }
    },
    {
      "metadata": {"name": "helper-1", "uid": "helper-uid-1", "labels": {"app": "loss-helper-a"}},
      "spec": {
        "nodeName": "k8s-worker-2",
        "volumes": [{"name": "cri-socket", "hostPath": {"path": "/run/k3s/containerd/containerd.sock"}}],
        "containers": [{
          "name": "loss", "image": "go-runner:3.31.0",
          "env": [
            {"name": "TARGETS", "value": "nats-1:inari-e2e:nats:false"},
            {"name": "CONTAINER_RUNTIME", "value": "containerd"},
            {"name": "SOCKET_PATH", "value": "/run/k3s/containerd/containerd.sock"}
          ],
          "volumeMounts": [{"name": "cri-socket", "mountPath": "/run/k3s/containerd/containerd.sock"}]
        }]
      },
      "status": {
        "phase": "Pending", "reason": "ImagePullBackOff", "message": "pull failed",
        "conditions": [{"type": "PodScheduled", "status": "True", "reason": "Scheduled"}],
        "containerStatuses": [{"name": "loss", "image": "go-runner:3.31.0", "state": {"waiting": {"reason": "ImagePullBackOff", "message": "pull failed"}}}]
      }
    },
    {
      "metadata": {"name": "helper-2", "uid": "helper-uid-2", "labels": {"app": "loss-helper-a"}},
      "spec": {
        "nodeName": "k8s-worker-3",
        "volumes": [{"name": "cri-socket", "hostPath": {"path": "/run/k3s/containerd/containerd.sock"}}],
        "containers": [{
          "name": "loss", "image": "go-runner:3.31.0",
          "env": [
            {"name": "TARGETS", "value": "nats-2:inari-e2e:nats:false"},
            {"name": "CONTAINER_RUNTIME", "value": "containerd"},
            {"name": "SOCKET_PATH", "value": "/run/k3s/containerd/containerd.sock"}
          ],
          "volumeMounts": [{"name": "cri-socket", "mountPath": "/run/k3s/containerd/containerd.sock"}]
        }]
      },
      "status": {
        "phase": "Succeeded",
        "containerStatuses": [{"name": "loss", "image": "go-runner:3.31.0", "imageID": "sha256:helper-2", "state": {"terminated": {"reason": "Completed", "exitCode": 0, "finishedAt": "2026-11-13T14:02:00Z"}}}]
      }
    },
    {"metadata": {"name": "runner", "uid": "runner-uid", "labels": {"app": "loss-runner"}}, "spec": {"containers": [{"name": "runner"}]}, "status": {}}
  ]
}`

func TestHelperEvidence(t *testing.T) {
	helpers, err := collectHelperEvidence([]byte(helperPodsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(helpers) != 3 {
		t.Fatalf("helper count=%d, want 3", len(helpers))
	}
	byNode := make(map[string]HelperPodEvidence, len(helpers))
	for _, helper := range helpers {
		byNode[helper.Node] = helper
	}
	worker1 := byNode["k8s-worker-1"]
	if worker1.Pod != "helper-0" || worker1.UID != "helper-uid-0" || worker1.Targets != "nats-0:inari-e2e:nats:false" || worker1.ContainerRuntime != "containerd" || worker1.SocketPath != "/run/k3s/containerd/containerd.sock" || worker1.SocketHostPath != worker1.SocketPath {
		t.Fatalf("incomplete worker-1 helper evidence: %+v", worker1)
	}
	if len(worker1.Containers) != 1 || worker1.Containers[0].ImageID != "sha256:helper-0" || worker1.Containers[0].State != "running" {
		t.Fatalf("worker-1 container evidence: %+v", worker1.Containers)
	}
	worker2 := byNode["k8s-worker-2"]
	if worker2.Phase != "Pending" || worker2.Containers[0].State != "waiting" || worker2.Containers[0].Reason != "ImagePullBackOff" || worker2.Containers[0].Message != "pull failed" {
		t.Fatalf("worker-2 pull evidence: %+v", worker2)
	}
	worker3 := byNode["k8s-worker-3"]
	if worker3.Containers[0].State != "terminated" || worker3.Containers[0].ExitCode == nil || *worker3.Containers[0].ExitCode != 0 || worker3.Containers[0].FinishedAt == "" {
		t.Fatalf("worker-3 termination evidence: %+v", worker3)
	}
	encoded, err := json.Marshal(helpers)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "do-not-archive") || strings.Contains(string(encoded), "PASSWORD") {
		t.Fatalf("helper evidence leaked an unapproved env value: %s", encoded)
	}
	if err := validateHelperCoverage(helpers, lifecycleTargets()); err != nil {
		t.Fatalf("valid target/helper mapping rejected: %v", err)
	}
}

func TestHelperCoverageRequiresEveryWorkerTarget(t *testing.T) {
	helpers, err := collectHelperEvidence([]byte(helperPodsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(helpers) != 3 {
		t.Fatalf("helper count=%d, want 3", len(helpers))
	}
	missing := helpers[1:]
	if err := validateHelperCoverage(missing, lifecycleTargets()); err == nil || !strings.Contains(err.Error(), "nats-0") || !strings.Contains(err.Error(), "k8s-worker-1") {
		t.Fatalf("missing helper error=%v, want target and worker", err)
	}
	cloneHelpers := func() []HelperPodEvidence {
		cloned := append([]HelperPodEvidence(nil), helpers...)
		for i := range cloned {
			cloned[i].Containers = append([]ContainerEvidence(nil), helpers[i].Containers...)
		}
		return cloned
	}
	for _, tt := range []struct {
		name   string
		mutate func([]HelperPodEvidence)
		want   string
	}{
		{name: "wrong socket hostPath", mutate: func(h []HelperPodEvidence) { h[0].SocketHostPath = "/run/containerd/containerd.sock" }, want: "socket"},
		{name: "missing helper phase", mutate: func(h []HelperPodEvidence) { h[0].Phase = "" }, want: "phase"},
		{name: "missing running imageID", mutate: func(h []HelperPodEvidence) { h[0].Containers[0].ImageID = "" }, want: "imageID"},
		{name: "missing waiting reason", mutate: func(h []HelperPodEvidence) { h[1].Containers[0].Reason = "" }, want: "waiting reason"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mutated := cloneHelpers()
			tt.mutate(mutated)
			if err := validateHelperCoverage(mutated, lifecycleTargets()); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}
	withoutSocketMount := strings.Replace(helperPodsJSON, `"volumeMounts": [{"name": "cri-socket", "mountPath": "/run/k3s/containerd/containerd.sock"}]`, `"volumeMounts": []`, 1)
	withoutMountHelpers, err := collectHelperEvidence([]byte(withoutSocketMount))
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHelperCoverage(withoutMountHelpers, lifecycleTargets()); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("unmounted socket error=%v, want socket evidence failure", err)
	}
}

func TestArchiveEngineEvidence(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeRunner{responses: map[string]string{
		"get chaosengine": `{"status":{}}`,
		"get pods":        helperPodsJSON,
		"logs":            "runner/helper logs",
	}}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{
		Definition:    engineDefinition{Key: "nats-outage"},
		Name:          "engine-1",
		RunningResult: []byte(`{"phase":"Running"}`),
		RawResult:     []byte(`{"phase":"Completed"}`),
	}
	helpers, err := archiveEngine(context.Background(), kube, engine, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(helpers) != 3 {
		t.Fatalf("archived helper count=%d, want 3", len(helpers))
	}
	for _, name := range []string{
		filepath.Join("results", "nats-outage-running.json"),
		filepath.Join("results", "nats-outage.json"),
		filepath.Join("engines-live", "nats-outage.json"),
		filepath.Join("helpers", "nats-outage.json"),
		filepath.Join("logs", "nats-outage.log"),
	} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read evidence %s: %v", name, err)
		}
		if len(raw) == 0 {
			t.Fatalf("evidence %s is empty", name)
		}
	}
}

func TestArchiveEngineReportsEvidenceErrors(t *testing.T) {
	runner := &fakeRunner{err: errors.New("kubectl evidence read failed")}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{Definition: engineDefinition{Key: "nats-outage"}, Name: "engine-1", RawResult: []byte(`{}`)}
	if _, err := archiveEngine(context.Background(), kube, engine, t.TempDir()); err == nil || !strings.Contains(err.Error(), "kubectl evidence read failed") {
		t.Fatalf("archive error=%v, want evidence read failure", err)
	}
}

func TestArchiveEngineReportsEvidenceWriteFailures(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "results"), []byte("blocks the results directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{responses: map[string]string{
		"get chaosengine": `{"status":{}}`,
		"get pods":        helperPodsJSON,
		"logs":            "runner/helper logs",
	}}
	kube := &KubeClient{Binary: "kubectl", Namespace: e2eNamespace, Runner: runner}
	engine := &Engine{
		Definition:    engineDefinition{Key: "nats-outage"},
		Name:          "engine-1",
		RunningResult: []byte(`{"phase":"Running"}`),
		RawResult:     []byte(`{"phase":"Completed"}`),
	}
	if _, err := archiveEngine(context.Background(), kube, engine, dir); err == nil || !strings.Contains(err.Error(), "results") {
		t.Fatalf("archive error=%v, want visible results write/setup failure", err)
	}
}
