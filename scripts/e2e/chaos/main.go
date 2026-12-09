package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	os.Exit(realMain(os.Getenv, os.Stdout))
}

func realMain(getenv func(string) string, stdout io.Writer) int {
	outDir, evidenceDir := artifactDirs(getenv)
	if err := makeArtifactDirs(outDir, evidenceDir); err != nil {
		fmt.Fprintf(stdout, "CONFIGURATION ERROR: artifact directories: %v\n", err)
		return 2
	}
	report := &Report{Scenario: scenarioName(getenv("CHAOS_SCENARIO")), RunID: getenv("E2E_RUN_ID")}
	cfg, err := loadConfig(getenv)
	if err != nil {
		report.Add("configuration", err, "validation stopped before any Kubernetes read or mutation")
		return finish(report, outDir, evidenceDir, stdout)
	}
	report.Scenario = cfg.Scenario.Name

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner := ExecRunner{Stdout: stdout}
	kube := &KubeClient{Binary: cfg.Kubectl, Namespace: cfg.Namespace, Runner: runner}
	api := NewAPIClient(cfg)
	playwright := &Playwright{
		Runner:      runner,
		UIDir:       cfg.UIDir,
		EvidenceDir: cfg.EvidenceDir,
		Env: []string{
			"CI=1",
			"E2E_RUN_ID=" + cfg.RunID,
			"CHAOS_SCENARIO=" + cfg.Scenario.Name,
		},
	}
	execute(ctx, cfg, report, kube, api, playwright)
	return finish(report, cfg.OutDir, cfg.EvidenceDir, stdout)
}

func finish(report *Report, outDir, evidenceDir string, stdout io.Writer) int {
	var errs []error
	if err := report.WriteEvidence(filepath.Join(evidenceDir, "driver-report.json")); err != nil {
		errs = append(errs, err)
	}
	if err := report.WriteJUnit(filepath.Join(outDir, "junit.xml")); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		fmt.Fprintf(stdout, "ERROR: writing chaos evidence/JUnit: %v\n", errors.Join(errs...))
		return 2
	}
	if report.Failed() {
		fmt.Fprintf(stdout, "== chaos.%s FAILED; JUnit and evidence archived\n", report.Scenario)
		return 1
	}
	fmt.Fprintf(stdout, "== chaos.%s passed; JUnit and evidence archived\n", report.Scenario)
	return 0
}

func recordTargetLifecycle(report *Report, key string, states []TargetLifecycle, lifecycleErr error) {
	if lifecycleErr != nil {
		report.Add(key+" native target set", lifecycleErr, "per-target native lifecycle is invalid or incomplete")
	}
	for _, state := range states {
		var err error
		if state.State != "complete" {
			err = fmt.Errorf("target %s@%s state=%s", state.Pod, state.Node, state.State)
		}
		report.Add(
			key+" target "+state.Pod+"@"+state.Node+" lifecycle",
			err,
			fmt.Sprintf("injected=%t reverted=%t state=%s", state.Injected, state.Reverted, state.State),
		)
	}
}

func cacheInjectionSnapshot(engine *Engine, raw []byte) {
	result, err := parseChaosResult(raw, engine.ResultName)
	if err == nil && result.Terminal() {
		// A terminal injection failure is not the running snapshot. Preserve
		// any earlier partial Running snapshot and retain this as terminal JSON.
		engine.RawResult = append([]byte(nil), raw...)
		return
	}
	engine.RunningResult = append([]byte(nil), raw...)
}

func isNetworkFault(engine *Engine) bool {
	return engine.Definition.Fault == "pod-network-latency" || engine.Definition.Fault == "pod-network-loss"
}

func recordHelperCoverage(report *Report, engine *Engine, helpers []HelperPodEvidence) {
	if !isNetworkFault(engine) {
		return
	}
	key := engine.Definition.Key
	helperErr := validateHelperCoverage(helpers, engine.Targets)
	report.Add(key+" helper coverage", helperErr, fmt.Sprintf("mapped %d engine-labelled helper pods to the exact pod/node snapshot", len(helpers)))
}

func recordNetworkLifecycle(report *Report, engine *Engine, evidenceDir string) {
	if !isNetworkFault(engine) {
		return
	}
	key := engine.Definition.Key
	var running, terminal ChaosResult
	var errs []error
	if len(engine.RunningResult) == 0 {
		errs = append(errs, fmt.Errorf("missing running ChaosResult for target lifecycle validation"))
	} else if parsed, err := parseChaosResult(engine.RunningResult, engine.ResultName); err != nil {
		errs = append(errs, fmt.Errorf("parse running ChaosResult: %w", err))
	} else {
		running = parsed
	}
	if len(engine.RawResult) == 0 {
		errs = append(errs, fmt.Errorf("missing terminal ChaosResult for target lifecycle validation"))
	} else if parsed, err := parseChaosResult(engine.RawResult, engine.ResultName); err != nil {
		errs = append(errs, fmt.Errorf("parse terminal ChaosResult: %w", err))
	} else {
		terminal = parsed
	}
	states, lifecycleErr := networkTargetLifecycle(running, terminal, engine.Targets)
	errs = append(errs, lifecycleErr)
	recordTargetLifecycle(report, key, states, errors.Join(errs...))
	lifecycleJSON, err := json.MarshalIndent(states, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(evidenceDir, "lifecycle-"+key+".json"), append(lifecycleJSON, '\n'), 0o644)
	}
	if err != nil {
		report.Add(key+" lifecycle evidence", err, "")
	}
}

func execute(ctx context.Context, cfg Config, report *Report, kube *KubeClient, api *APIClient, playwright *Playwright) {
	if err := preflight(ctx, kube); err != nil {
		report.Add("Litmus/operator preflight", err, "CRDs are proven Established by GitOps installation; API discovery and operator readiness are rechecked here")
		return
	}
	if err := ensureNoStaleResources(ctx, kube, cfg.RunID); err != nil {
		report.Add("stale-resource preflight", err, "")
		return
	}
	if cfg.Scenario.RequiresCNPG {
		if err := waitCNPGHealthy(ctx, kube, "", false); err != nil {
			report.Add("three-instance CNPG preflight", err, "failover is invalid until all three e2e instances are healthy")
			return
		}
	}
	if err := playwright.Prepare(ctx); err != nil {
		report.Add("Playwright dependency setup", err, "npm ci failed before fault injection")
		return
	}
	baseline := playwright.Run(ctx, cfg.Scenario, "baseline", "")
	report.Add("baseline Playwright @smoke", baseline.Err, baseline.Output)
	if baseline.Err != nil {
		return
	}

	state := &DomainState{}
	if err := prepareScenario(ctx, cfg, api, kube, state); err != nil {
		report.Add("scenario fixture/precondition", err, "no fault injected")
		_ = state.WriteEvidence(filepath.Join(cfg.EvidenceDir, "domain-probes.json"))
		return
	}

	var engines []*Engine
	negativeNativeFailed := false
	negativeUIFailed := false
	negativeAPIFailed := false

	for _, key := range cfg.Scenario.Engines {
		if key == "openfga-timeout" {
			if err := prepareOpenFGATimeout(ctx, cfg, api, state); err != nil {
				report.Add("OpenFGA fresh tenant/token prevalidation", err, "second fault not injected")
				break
			}
			report.Add("OpenFGA fresh tenant/token prevalidation", nil, "fresh object readable; PEP cache TTL expired before timeout window")
		}

		targets, err := resolveTargetSnapshot(ctx, cfg, kube, key)
		if err != nil {
			report.Add(key+" target snapshot", err, "empty or invalid targets fail closed; no engine applied")
			break
		}
		names := targetNames(targets)
		engine, err := renderEngine(cfg, key, names)
		if err != nil {
			report.Add(key+" manifest rendering", err, "")
			break
		}
		engine.Targets = append([]TargetEvidence(nil), targets...)
		if err := engine.WriteManifests(cfg.EvidenceDir); err != nil {
			report.Add(key+" evidence setup", err, "")
			break
		}
		targetEvidence, err := json.MarshalIndent(map[string]any{
			"engine": engine.Name, "pods": names, "targets": targets, "destinationHosts": engine.Definition.DestinationHosts,
		}, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(cfg.EvidenceDir, "target-"+key+".json"), append(targetEvidence, '\n'), 0o644)
		}
		if err != nil {
			report.Add(key+" target evidence", err, "no engine applied")
			break
		}
		report.Add(key+" target snapshot", nil, string(targetEvidence))

		// Record intent before apply so even a partially successful API write is
		// followed by exact-name cleanup on the failure path.
		engine.ExperimentApplied = true
		engines = append(engines, engine)
		if err := kube.Apply(ctx, engine.Experiment); err != nil {
			report.Add(key+" experiment definition", err, "")
			break
		}

		var ui *PlaywrightHandle
		if engine.Definition.Playwright {
			marker := filepath.Join(cfg.EvidenceDir, "marker-"+key+".json")
			_ = os.Remove(marker)
			ui = playwright.Start(ctx, cfg.Scenario, key, marker)
			if err := ui.WaitMarker(ctx); err != nil {
				ui.Cancel()
				result := ui.Wait()
				report.Add(key+" first-test synchronization", errors.Join(err, result.Err), result.Output)
				break
			}
		}

		engine.Applied = true // cleanup intent, including partial apply failures
		if err := kube.Apply(ctx, engine.Manifest); err != nil {
			report.Add(key+" engine apply", err, "")
			if ui != nil {
				ui.Cancel()
				ui.Wait()
			}
			break
		}
		report.Add(key+" engine apply", nil, engine.Name)

		runningRaw, runningErr := waitForResult(ctx, kube, engine, false)
		cacheInjectionSnapshot(engine, runningRaw)
		if runningErr != nil {
			report.Add(key+" injection evidence", runningErr, string(runningRaw))
			if ui != nil {
				ui.Cancel()
				result := ui.Wait()
				report.Add(key+" Playwright after failed injection", result.Err, result.Output)
			}
			helperEvidence, archiveErr := archiveEngine(ctx, kube, engine, cfg.EvidenceDir)
			report.Add(key+" evidence archive", archiveErr, "running/terminal results, helper status, and engine/helper logs")
			recordHelperCoverage(report, engine, helperEvidence)
			recordNetworkLifecycle(report, engine, cfg.EvidenceDir)
			break
		}
		report.Add(key+" injection evidence", nil, "ChaosResult phase=Running with a nonempty exact target snapshot")

		duringErr := duringEngine(ctx, cfg, api, kube, key, state)
		if cfg.Scenario.Negative {
			negativeAPIFailed = duringErr == nil
			if duringErr == nil {
				report.Add("negative-control API outage observed", nil, "the pre-fault 401 probe no longer succeeds")
			} else {
				report.Add("negative-control API outage observed", duringErr, "")
			}
		} else {
			report.Add(key+" scenario invariant during fault", duringErr, "independent domain assertion")
		}

		if ui != nil {
			result := ui.Wait()
			if cfg.Scenario.Negative {
				negativeUIFailed = result.Err != nil
				if result.Err != nil {
					report.Add("negative-control steady-state failure observed", nil, result.Output)
				} else {
					report.Add("negative-control steady-state failure observed", fmt.Errorf("Playwright unexpectedly passed during a full server outage"), result.Output)
				}
			} else {
				report.Add(key+" during-fault Playwright", result.Err, result.Output)
			}
		}

		raw, terminalErr := waitForResult(ctx, kube, engine, true)
		engine.RawResult = raw
		helperEvidence, archiveErr := archiveEngine(ctx, kube, engine, cfg.EvidenceDir)
		report.Add(key+" evidence archive", archiveErr, "running/terminal results, helper status, and engine/helper logs")
		recordHelperCoverage(report, engine, helperEvidence)
		if terminalErr != nil {
			report.Add(key+" native ChaosResult", terminalErr, string(raw))
			recordNetworkLifecycle(report, engine, cfg.EvidenceDir)
			break
		}
		result, parseErr := parseChaosResult(raw, engine.ResultName)
		if parseErr != nil {
			report.Add(key+" native ChaosResult", parseErr, string(raw))
			recordNetworkLifecycle(report, engine, cfg.EvidenceDir)
			break
		}
		score, scoreErr := result.Score()
		if !cfg.Scenario.Negative && scoreErr == nil {
			scoreErr = result.RequireFullScore()
		}
		report.Add(key+" resilience score = "+score+"%", scoreErr, "native Litmus probeSuccessPercentage, unchanged; positive scenarios require 100%")
		if cfg.Scenario.Negative {
			negativeNativeFailed = result.FailedAsExpected()
			if negativeNativeFailed {
				report.Add("negative-control native failure observed", nil, fmt.Sprintf("phase=%s verdict=%s score=%s%%", result.Phase(), result.Verdict(), score))
			} else {
				report.Add("negative-control native failure observed", fmt.Errorf("native phase=%s verdict=%s did not fail", result.Phase(), result.Verdict()), string(raw))
			}
		} else {
			report.Add(key+" native phase/verdict", result.Passed(), fmt.Sprintf("phase=%s verdict=%s probeSuccessPercentage=%s%%", result.Phase(), result.Verdict(), score))
		}
		recordNetworkLifecycle(report, engine, cfg.EvidenceDir)

		if report.Failed() {
			break
		}
	}

	// Cleanup has a fresh context: cancellation of the driver must still stop
	// the native fault and remove only the exact run-scoped resources.
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cleanupCancel()
	for i := len(engines) - 1; i >= 0; i-- {
		engine := engines[i]
		if err := CleanupEngine(cleanupCtx, kube, engine); err != nil {
			report.Add(engine.Definition.Key+" cleanup", err, "stop/delete attempted for exact recorded names")
			continue
		}
		report.Add(engine.Definition.Key+" cleanup", nil, engine.Name)
		if engine.Applied {
			if err := leftoverResources(cleanupCtx, kube, engine, cfg.RunID); err != nil {
				report.Add(engine.Definition.Key+" leftover check", err, "no broad-label deletion was attempted")
			} else {
				report.Add(engine.Definition.Key+" leftover check", nil, "no run/engine-labelled resources remain")
			}
		}
	}

	recoveryCtx := cleanupCtx
	if ctx.Err() == nil {
		var cancel context.CancelFunc
		recoveryCtx, cancel = context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
	}
	if err := recoverScenario(recoveryCtx, cfg, api, kube, state); err != nil {
		report.Add("domain recovery", err, "")
	} else {
		report.Add("domain recovery", nil, "scenario-specific recovery assertions passed")
	}
	for _, engine := range engines {
		if engine.Definition.Key != "nats-outage" || !engine.Applied {
			continue
		}
		pods, err := listPods(recoveryCtx, kube, natsPodSelector)
		if err == nil {
			err = reconcileTargetSnapshot(pods, engine.Targets)
		}
		report.Add(engine.Definition.Key+" target recovery", err, "exact target pod names, UIDs, nodes, containers, and Ready state match the pre-fault snapshot")
	}
	recovery := playwright.Run(recoveryCtx, cfg.Scenario, "recovery", "")
	report.Add("recovery Playwright @smoke", recovery.Err, recovery.Output)
	if err := state.WriteEvidence(filepath.Join(cfg.EvidenceDir, "domain-probes.json")); err != nil {
		report.Add("domain evidence", err, "")
	}

	if cfg.Scenario.Negative {
		switch {
		case negativeNativeFailed && negativeUIFailed && negativeAPIFailed:
			// The negative control is effective only when the run is red. Keep a
			// deliberate failing testcase after all cleanup/recovery checks.
			report.Add("negative-control intentional workflow failure", fmt.Errorf("negative control was effective; this manual run must fail by design"), "native probes, API, and Playwright all observed the outage; cleanup and recovery completed")
		default:
			report.Add("negative-control intentional workflow failure", fmt.Errorf("negative control ineffective (native=%t UI=%t API=%t)", negativeNativeFailed, negativeUIFailed, negativeAPIFailed), "the outage did not affect every required probe; do not claim negative-control validation")
		}
	}
}

func archiveEngine(ctx context.Context, kube *KubeClient, engine *Engine, evidenceDir string) ([]HelperPodEvidence, error) {
	var errs []error
	for _, dir := range []string{"results", "logs", "engines-live", "helpers"} {
		if err := os.MkdirAll(filepath.Join(evidenceDir, dir), 0o755); err != nil {
			errs = append(errs, fmt.Errorf("create evidence directory %s: %w", dir, err))
		}
	}
	write := func(relative string, raw []byte) {
		if err := os.WriteFile(filepath.Join(evidenceDir, relative), raw, 0o644); err != nil {
			errs = append(errs, fmt.Errorf("write evidence %s: %w", relative, err))
		}
	}
	if len(engine.RunningResult) > 0 {
		write(filepath.Join("results", engine.Definition.Key+"-running.json"), engine.RunningResult)
	}
	if len(engine.RawResult) > 0 {
		write(filepath.Join("results", engine.Definition.Key+".json"), engine.RawResult)
	}
	if raw, err := kube.GetJSON(ctx, "chaosengine", engine.Name); err != nil {
		errs = append(errs, fmt.Errorf("read live ChaosEngine: %w", err))
	} else {
		write(filepath.Join("engines-live", engine.Definition.Key+".json"), raw)
	}
	var helpers []HelperPodEvidence
	rawPods, err := kube.Output(ctx, nil, "get", "pods", "-l", "chaosEngineName="+engine.Name, "-o", "json")
	if err != nil {
		errs = append(errs, fmt.Errorf("read helper pods: %w", err))
	} else {
		helpers, err = collectHelperEvidence([]byte(rawPods))
		if err != nil {
			errs = append(errs, err)
		} else {
			raw, marshalErr := json.MarshalIndent(helpers, "", "  ")
			if marshalErr != nil {
				errs = append(errs, fmt.Errorf("encode helper evidence: %w", marshalErr))
			} else {
				write(filepath.Join("helpers", engine.Definition.Key+".json"), append(raw, '\n'))
			}
		}
	}
	logs, err := kube.Output(ctx, nil, "logs", "-l", "chaosEngineName="+engine.Name, "--all-containers=true", "--prefix=true", "--tail=-1")
	if err != nil {
		errs = append(errs, fmt.Errorf("read engine/helper logs: %w", err))
	} else {
		write(filepath.Join("logs", engine.Definition.Key+".log"), []byte(logs))
	}
	return helpers, errors.Join(errs...)
}
