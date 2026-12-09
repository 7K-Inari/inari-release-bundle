package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	os.Exit(realMain(os.Getenv, os.Stdout))
}

func realMain(getenv func(string) string, stdout io.Writer) int {
	outDir, evidenceDir := getenv("OUT_DIR"), getenv("EVIDENCE_DIR")
	report := &Report{RunID: getenv("E2E_RUN_ID")}
	if outDir == "" || evidenceDir == "" {
		report.Add("configuration", errors.New("OUT_DIR and EVIDENCE_DIR are required"), "no Kubernetes call was made")
		return finishReset(report, outDir, evidenceDir, stdout)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		report.Add("configuration", err, "could not create output directory")
		return finishReset(report, outDir, evidenceDir, stdout)
	}
	if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
		report.Add("configuration", err, "could not create evidence directory")
		return finishReset(report, outDir, evidenceDir, stdout)
	}
	cfg, err := loadConfig(getenv)
	if err != nil {
		report.Add("configuration", err, "validation stopped before any Kubernetes call")
		return finishReset(report, cfg.OutDir, cfg.EvidenceDir, stdout)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ops := NewKubeOps(cfg, ExecRunner{Stdout: stdout})
	switch cfg.Mode {
	case "recover":
		err = executeRecover(ctx, cfg, ops, report)
	case "reenable":
		err = executeReenable(ctx, cfg, ops, report)
	default:
		err = fmt.Errorf("unsupported RESET_MODE %q", cfg.Mode)
	}
	if err != nil {
		fmt.Fprintf(stdout, "reset phase failed in %s mode; failure evidence retained\n", cfg.Mode)
	}
	return finishReset(report, cfg.OutDir, cfg.EvidenceDir, stdout)
}

func finishReset(report *Report, outDir, evidenceDir string, stdout io.Writer) int {
	var errs []error
	if outDir == "" {
		outDir = os.TempDir()
	}
	if evidenceDir == "" {
		evidenceDir = os.TempDir()
	}
	if err := report.Write(filepath.Join(evidenceDir, "driver-report.json")); err != nil {
		errs = append(errs, err)
	}
	if err := report.WriteJUnit(filepath.Join(outDir, "junit.xml")); err != nil {
		errs = append(errs, err)
	}
	if err := report.WriteTimings(filepath.Join(evidenceDir, "timings.json")); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		fmt.Fprintf(stdout, "ERROR: writing reset evidence/JUnit: %v\n", errors.Join(errs...))
		return 2
	}
	if report.Failed() {
		fmt.Fprintln(stdout, "== nightly reset FAILED; no restore or scheduled evidence is claimed")
		return 1
	}
	fmt.Fprintln(stdout, "== nightly reset phase passed; offline implementation is not itself restore evidence")
	return 0
}
