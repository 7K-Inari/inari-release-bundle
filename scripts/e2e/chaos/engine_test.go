package main

import (
	"context"
	"strings"
	"testing"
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

type fakeRunner struct {
	commands []recordedCommand
	output   string
}

func (f *fakeRunner) Run(_ context.Context, _ string, _ []string, _ []byte, name string, args ...string) (string, error) {
	f.commands = append(f.commands, recordedCommand{name: name, args: append([]string(nil), args...)})
	return f.output, nil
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
