package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func extractDRScripts(t *testing.T) []string {
	t.Helper()
	raw := resetRepoFile(t, "scripts", "e2e", "chainsaw", "dr", "restored-content", "chainsaw-test.yaml")
	lines := strings.Split(raw, "\n")
	var scripts []string
	for index := 0; index < len(lines); index++ {
		if !strings.Contains(lines[index], "content: |") {
			continue
		}
		indent := len(lines[index]) - len(strings.TrimLeft(lines[index], " "))
		var block []string
		for index++; index < len(lines); index++ {
			line := lines[index]
			if strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " ")) <= indent {
				index--
				break
			}
			if strings.TrimSpace(line) == "" {
				block = append(block, "")
				continue
			}
			remove := indent + 2
			if len(line) < remove {
				block = append(block, "")
			} else {
				block = append(block, line[remove:])
			}
		}
		scripts = append(scripts, strings.Join(block, "\n"))
	}
	if len(scripts) < 2 {
		t.Fatalf("expected restored-content shell blocks, got %d", len(scripts))
	}
	return scripts
}

const fakeDRKubectl = `#!/bin/sh
set -eu
args="$*"
case "$args" in
  *"get cluster postgresql"*)
    uid=restored-uid
    plugins='[]'
    [ "${DR_SCENARIO:-success}" = same-restore ] && uid=source-uid
    [ "${DR_SCENARIO:-success}" = plugins-present ] && plugins='[{"name":"barman-cloud.cloudnative-pg.io"}]'
    printf '{"metadata":{"uid":"%s"},"spec":{"plugins":%s}}\n' "$uid" "$plugins"
    ;;
  *"get backup e2e-nightly-reset-current"*)
    uid=backup-uid
    [ "${DR_SCENARIO:-success}" = wrong-backup ] && uid=other-backup
    printf '%s' "$uid"
    ;;
  *"get pod"*) printf 'postgresql-1' ;;
  *"exec -i postgresql-1"*)
    case "$args" in
      *e2e_nightly_reset_markers*)
        case "${DR_SCENARIO:-success}" in
          marker-missing) exit 0 ;;
          marker-duplicate) printf 'run|nonce|source-uid|1780000000\nrun|nonce|source-uid|1780000000\n' ;;
          wrong-nonce) printf 'run|wrong|source-uid|1780000000\n' ;;
          wrong-timestamp) printf 'run|nonce|source-uid|1780000001\n' ;;
          wrong-source) printf 'run|nonce|other-source|1780000000\n' ;;
          *) printf 'run|nonce|source-uid|1780000000\n' ;;
        esac
        ;;
      *"SELECT count(*) FROM realm"*)
        [ "${DR_SCENARIO:-success}" = realm-missing ] && printf '0\n' || printf '1\n'
        ;;
      *pg_tables*)
        [ "${DR_SCENARIO:-success}" = no-tables ] && printf '0\n' || printf '5\n'
        ;;
      *) exit 1 ;;
    esac
    ;;
  *"exec deployment/nats-box"*)
    [ "${DR_SCENARIO:-success}" = openfga-missing ] && printf '{"stores":[]}\n' || printf '{"stores":[{"name":"inari"}]}\n'
    ;;
  *) echo "unexpected fake kubectl: $args" >&2; exit 1 ;;
esac
`

func TestActualDRShellBlocksOffline(t *testing.T) {
	scripts := extractDRScripts(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(fakeDRKubectl), 0o755); err != nil {
		t.Fatal(err)
	}
	baseEnv := []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"),
		"NAMESPACE=inari-e2e",
		"NONCE=nonce",
		"SOURCE_UID=source-uid",
		"RESTORE_UID=restored-uid",
		"BACKUP_UID=backup-uid",
		"COMMITTED_AT_UNIX=1780000000",
	}
	for _, scenario := range []string{"success", "marker-missing", "marker-duplicate", "wrong-nonce", "wrong-timestamp", "wrong-source", "same-restore", "wrong-backup", "realm-missing", "no-tables", "openfga-missing", "plugins-present", "legacy"} {
		t.Run(scenario, func(t *testing.T) {
			failures := 0
			runID := "run"
			if scenario == "legacy" {
				runID = "legacy"
			}
			for index, script := range scripts {
				cmd := exec.Command("sh", "-c", script)
				env := append([]string(nil), baseEnv...)
				env = append(env, "DR_SCENARIO="+scenario, "RUN_ID="+runID)
				cmd.Env = env
				output, err := cmd.CombinedOutput()
				if err != nil {
					failures++
				}
				if (scenario == "success" || scenario == "legacy") && err != nil {
					t.Errorf("script %d failed: %v\n%s", index, err, output)
				}
			}
			if scenario != "success" && scenario != "legacy" && failures == 0 {
				t.Fatalf("negative scenario %s passed every DR shell block", scenario)
			}
		})
	}
}
