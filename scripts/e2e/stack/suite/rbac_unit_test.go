//go:build e2e

package suite

import "testing"

func TestRBACRoleForTeam(t *testing.T) {
	bindings := `  name: tenant-e2e-org-viewers-viewer
  name: tenant-e2e-org-developers-editor
`
	for _, test := range []struct {
		name     string
		bindings string
		want     string
	}{
		{name: "baseline viewer", bindings: bindings, want: "viewer"},
		{name: "post-flip editor", bindings: "  name: tenant-e2e-org-viewers-editor\n", want: "editor"},
		{name: "multiple roles rejected", bindings: bindings + "  name: tenant-e2e-org-viewers-editor\n", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := rbacRoleForTeam(test.bindings, "e2e-org", "viewers")
			if test.want == "" {
				if err == nil {
					t.Fatalf("rbacRoleForTeam() = %q without an error, want multiple-role rejection", got)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("rbacRoleForTeam() = %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestRBACRoleForTeamSupportsCustomAndSingleRoles(t *testing.T) {
	bindings := "  name: tenant-e2e-org-viewers-custom-auditor\n"
	got, err := rbacRoleForTeam(bindings, "e2e-org", "viewers")
	if err != nil || got != "custom-auditor" {
		t.Fatalf("custom role = %q, %v", got, err)
	}
	if _, err := rbacRoleForTeam("", "e2e-org", "viewers"); err == nil {
		t.Fatal("missing team mapping accepted")
	}
}
