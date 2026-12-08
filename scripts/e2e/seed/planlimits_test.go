package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnsureOrganizationPlanLimitsAddsOnlyMissingAttribute(t *testing.T) {
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/realms/inari/organizations/kc-1" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "kc-1", "alias": "e2e-org", "attributes": map[string]any{"other": []string{"keep"}},
			})
		case http.MethodPut:
			puts++
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["id"] != "kc-1" || body["alias"] != "e2e-org" {
				t.Fatalf("full representation was not preserved: %+v", body)
			}
			attrs := body["attributes"].(map[string]any)
			if got := attrs["other"].([]any)[0]; got != "keep" {
				t.Fatalf("other attribute = %v", got)
			}
			if got := attrs[planLimitsAttribute].([]any)[0]; got != `{"allFeatures":true}` {
				t.Fatalf("plan limits = %v", got)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	kc := NewKC(srv.URL, "inari")
	kc.HTTP = srv.Client()
	if err := kc.EnsureOrganizationPlanLimits("admin", "kc-1"); err != nil {
		t.Fatal(err)
	}
	if puts != 1 {
		t.Fatalf("PUT count = %d, want 1", puts)
	}
}

func TestEnsureOrganizationPlanLimitsPreservesConfiguredPlan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("configured plan must not be overwritten: %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "kc-1", "attributes": map[string]any{planLimitsAttribute: []string{`{"maxClusters":0}`}},
		})
	}))
	defer srv.Close()

	kc := NewKC(srv.URL, "inari")
	kc.HTTP = srv.Client()
	if err := kc.EnsureOrganizationPlanLimits("admin", "kc-1"); err != nil {
		t.Fatal(err)
	}
}
