package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeScoreCannotMaskOtherFailure(t *testing.T) {
	report := &Report{Scenario: "keycloak-latency", RunID: "run-1"}
	report.Add("native phase/verdict", nil, "Completed/Pass")
	report.Add("resilience score = 100%", nil, "native score")
	report.Add("during-fault Playwright", errors.New("smoke failed"), "browser red")
	path := filepath.Join(t.TempDir(), "junit.xml")
	if err := report.WriteJUnit(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	xml := string(raw)
	for _, want := range []string{`name="chaos.keycloak-latency"`, `failures="1"`, `resilience score = 100%`, `time="0.000"`, "smoke failed"} {
		if !strings.Contains(xml, want) {
			t.Fatalf("JUnit missing %q:\n%s", want, xml)
		}
	}
	if strings.Contains(xml, "<skipped") || strings.Contains(xml, `time=""`) {
		t.Fatalf("invalid synthetic JUnit:\n%s", xml)
	}
}

func TestEmptyReportStillFailsLoud(t *testing.T) {
	report := &Report{Scenario: "configuration"}
	path := filepath.Join(t.TempDir(), "junit.xml")
	if err := report.WriteJUnit(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `failures="1"`) || !strings.Contains(string(raw), "driver produced no checks") {
		t.Fatalf("unexpected JUnit: %s", raw)
	}
}

func TestTargetLifecycleFailureIsIndependent(t *testing.T) {
	report := &Report{Scenario: "nats-outage", RunID: "run-1"}
	report.Add("native phase/verdict", nil, "Completed/Pass")
	states := []TargetLifecycle{
		{Pod: "nats-0", Node: "k8s-worker-1", Injected: true, Reverted: false, State: "revert-error"},
		{Pod: "nats-1", Node: "k8s-worker-2", Injected: true, Reverted: true, State: "complete"},
	}
	recordTargetLifecycle(report, "nats-outage", states, nil)
	if !report.Failed() {
		t.Fatal("native aggregate pass masked a target revert failure")
	}
	path := filepath.Join(t.TempDir(), "junit.xml")
	if err := report.WriteJUnit(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"nats-0@k8s-worker-1", "revert-error", `failures="1"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("JUnit missing %q:\n%s", want, text)
		}
	}
}
