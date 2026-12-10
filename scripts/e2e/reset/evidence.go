package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Check struct {
	Name     string        `json:"name"`
	Err      string        `json:"error,omitempty"`
	Output   string        `json:"output,omitempty"`
	Duration time.Duration `json:"duration"`
}

type Report struct {
	RunID     string  `json:"runId"`
	Checks    []Check `json:"checks"`
	lastAdded time.Time
	finalized bool
}

var sensitiveValuePattern = regexp.MustCompile(`(?i)(access[_-]?(?:secret[_-]?)?key(?:[_-]?id)?|secret(?:[_-]access)?[_-]?key|client[_-]?secret|password|token|secret)(\s*["']?\s*[:=]\s*["']?)([^\s,"'}]+)`)

func redact(value string) string {
	return sensitiveValuePattern.ReplaceAllString(value, `${1}${2}[REDACTED]`)
}

func (r *Report) Add(name string, err error, output string) {
	now := time.Now()
	if !r.lastAdded.IsZero() && len(r.Checks) > 0 {
		r.Checks[len(r.Checks)-1].Duration = now.Sub(r.lastAdded)
	}
	r.lastAdded = now
	r.finalized = false
	check := Check{Name: name, Output: redact(strings.TrimSpace(output))}
	if err != nil {
		check.Err = redact(err.Error())
	}
	r.Checks = append(r.Checks, check)
}

func (r *Report) finalizeTiming() {
	if r.finalized {
		return
	}
	if !r.lastAdded.IsZero() && len(r.Checks) > 0 {
		r.Checks[len(r.Checks)-1].Duration = time.Since(r.lastAdded)
	}
	r.finalized = true
}

func (r *Report) Failed() bool {
	for _, check := range r.Checks {
		if check.Err != "" {
			return true
		}
	}
	return false
}

func writeFileAtomic(path string, raw []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".reset-evidence-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (r *Report) Write(path string) error {
	r.finalizeTiming()
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o600)
}

func (r *Report) WriteTimings(path string) error {
	r.finalizeTiming()
	type phaseTiming struct {
		Name                 string  `json:"name"`
		DurationMilliseconds float64 `json:"durationMilliseconds"`
		Failed               bool    `json:"failed"`
	}
	timings := make([]phaseTiming, 0, len(r.Checks))
	for _, check := range r.Checks {
		timings = append(timings, phaseTiming{Name: check.Name, DurationMilliseconds: float64(check.Duration.Milliseconds()), Failed: check.Err != ""})
	}
	raw, err := json.MarshalIndent(map[string]any{"runId": r.RunID, "phases": timings}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o600)
}

type junitSuite struct {
	XMLName   xml.Name    `xml:"testsuite"`
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Time      string      `xml:"time,attr"`
	Testcases []junitCase `xml:"testcase"`
}

type junitCase struct {
	Classname string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	SystemOut string        `xml:"system-out"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

func junitSeconds(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	return strconv.FormatFloat(duration.Seconds(), 'f', 3, 64)
}

func (r *Report) WriteJUnit(path string) error {
	r.finalizeTiming()
	if len(r.Checks) == 0 {
		r.Add("driver outcome", errors.New("driver produced no checks"), "an empty report is never a skipped success")
	}
	suite := junitSuite{Name: "dr.nightly-reset", Tests: len(r.Checks)}
	var total time.Duration
	for _, check := range r.Checks {
		total += check.Duration
		testcase := junitCase{
			Classname: "dr.nightly-reset",
			Name:      check.Name,
			Time:      junitSeconds(check.Duration),
			SystemOut: check.Output,
		}
		if check.Err != "" {
			suite.Failures++
			testcase.Failure = &junitFailure{Message: check.Err, Body: check.Output}
		}
		suite.Testcases = append(suite.Testcases, testcase)
	}
	suite.Time = junitSeconds(total)
	raw, err := xml.MarshalIndent(suite, "", "  ")
	if err != nil {
		return err
	}
	raw = append([]byte(xml.Header), raw...)
	raw = append(raw, '\n')
	return writeFileAtomic(path, raw, 0o644)
}

func writeEvidenceJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o600)
}

func writeState(path string, state ResetState) error {
	if err := validateState(state); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o600)
}

func validateState(state ResetState) error {
	if state.SchemaVersion != 1 {
		return fmt.Errorf("state schemaVersion must be 1")
	}
	if !resetRunIDPattern.MatchString(state.RunID) {
		return fmt.Errorf("state runId is invalid")
	}
	if !resetSHAPattern.MatchString(state.SourceSHA) {
		return fmt.Errorf("state sourceSha is invalid")
	}
	if state.Backup.UID == "" || state.Restore.BackupUID != state.Backup.UID {
		return fmt.Errorf("state backup identity is missing or inconsistent")
	}
	if state.Restore.ClusterUID == "" || state.Restore.ClusterUID == state.Marker.SourceClusterUID {
		return fmt.Errorf("state restore identity is not a fresh cluster")
	}
	if state.NewServerName == "" || state.NewServerName == state.Backup.ServerName {
		return fmt.Errorf("state newServerName must differ from the source serverName")
	}
	return nil
}

func readState(path string) (ResetState, error) {
	var state ResetState
	raw, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, fmt.Errorf("decode reset state: %w", err)
	}
	if err := validateState(state); err != nil {
		return state, err
	}
	return state, nil
}

func writeDRValues(path string, state ResetState) error {
	if err := validateState(state); err != nil {
		return err
	}
	content := "# Non-secret runtime identity for dr/restored-content.\nreset:\n" +
		"  runId: " + strconv.Quote(state.RunID) + "\n" +
		"  nonce: " + strconv.Quote(state.Marker.Nonce) + "\n" +
		"  sourceClusterUid: " + strconv.Quote(state.Marker.SourceClusterUID) + "\n" +
		"  committedAtUnix: " + strconv.FormatInt(state.Marker.CommittedAt.Unix(), 10) + "\n" +
		"  backupUid: " + strconv.Quote(state.Backup.UID) + "\n" +
		"  restoreClusterUid: " + strconv.Quote(state.Restore.ClusterUID) + "\n" +
		"  newServerName: " + strconv.Quote(state.NewServerName) + "\n"
	return writeFileAtomic(path, []byte(content), 0o600)
}
