package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestRuntimeSettingRegistryIntegrity(t *testing.T) {
	specs := RuntimeSettingSpecs()
	if len(specs) == 0 {
		t.Fatal("expected non-empty runtime setting specs")
	}
	seenKeys := make(map[string]struct{}, len(specs))
	seenPaths := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		if !strings.HasPrefix(spec.Key, RuntimeSettingPrefix) {
			t.Fatalf("key %q missing prefix %q", spec.Key, RuntimeSettingPrefix)
		}
		if !validSystemSettingKeyPattern.MatchString(spec.Key) {
			t.Fatalf("key %q violates ck_gateway_system_setting_key pattern", spec.Key)
		}
		if _, dup := seenKeys[spec.Key]; dup {
			t.Fatalf("duplicate runtime setting key %q", spec.Key)
		}
		seenKeys[spec.Key] = struct{}{}
		joined := strings.Join(spec.Path, ".")
		if _, dup := seenPaths[joined]; dup {
			t.Fatalf("duplicate runtime setting path %q", joined)
		}
		seenPaths[joined] = struct{}{}
	}

	// Ensure every field in DefaultSharedRuntime is covered by a registered spec.
	defaults := DefaultSharedRuntime()
	var walk func(prefix []string, node map[string]any)
	walk = func(prefix []string, node map[string]any) {
		for k, v := range node {
			path := append(append([]string(nil), prefix...), k)
			joined := strings.Join(path, ".")
			if _, ok := seenPaths[joined]; ok {
				continue
			}
			if child, ok := v.(map[string]any); ok {
				walk(path, child)
				continue
			}
			t.Errorf("default shared runtime path %q is not registered in runtimeSpecDefs", joined)
		}
	}
	walk(nil, defaults)
}

func TestDiffSharedRuntimeToKVAndRoundTrip(t *testing.T) {
	defaults := DefaultSharedRuntime()
	diff, err := DiffSharedRuntimeToKV(defaults)
	if err != nil {
		t.Fatalf("DiffSharedRuntimeToKV(defaults) failed: %v", err)
	}
	if len(diff) != 0 {
		t.Fatalf("expected empty diff for defaults, got %#v", diff)
	}

	custom := cloneMap(defaults)
	section(custom, "proxy")["activityTimeout"] = "10m"
	section(custom, "acme")["email"] = "ops@example.org"
	section(custom, "listeners.proxyProtocol")["trustedCIDRs"] = []any{"10.0.0.0/8"}

	diff, err = DiffSharedRuntimeToKV(custom)
	if err != nil {
		t.Fatalf("DiffSharedRuntimeToKV(custom) failed: %v", err)
	}
	if len(diff) != 3 {
		t.Fatalf("expected 3 diff keys, got %d: %#v", len(diff), diff)
	}
	if diff["runtime.proxy.activity_timeout"] != "10m" || diff["runtime.acme.email"] != "ops@example.org" {
		t.Fatalf("unexpected diff values: %#v", diff)
	}

	rebuilt, err := BuildSharedRuntimeFromKV(diff)
	if err != nil {
		t.Fatalf("BuildSharedRuntimeFromKV failed: %v", err)
	}
	if !reflect.DeepEqual(rebuilt, custom) {
		t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", rebuilt, custom)
	}
}

func TestPlanRuntimeKVPatch(t *testing.T) {
	// Patching trusted_cidrs must keep default headerTimeout intact.
	plan, err := PlanRuntimeKVPatch(nil, map[string]any{
		"runtime.listeners.proxy_protocol.trusted_cidrs": []string{"10.1.0.0/16"},
	}, nil)
	if err != nil {
		t.Fatalf("PlanRuntimeKVPatch failed: %v", err)
	}
	if len(plan.Upserts) != 1 || len(plan.Deletes) != 0 {
		t.Fatalf("unexpected plan writes: upserts=%#v deletes=%#v", plan.Upserts, plan.Deletes)
	}
	doc := RuntimeDocument{Values: plan.Effective}
	if got, err := doc.Duration("listeners.proxyProtocol", "headerTimeout"); err != nil || got.String() != "30s" {
		t.Fatalf("headerTimeout = (%v, %v), want 30s", got, err)
	}

	// Setting a key back to its default deletes the override row.
	plan2, err := PlanRuntimeKVPatch(plan.NextOverrides, map[string]any{
		"runtime.listeners.proxy_protocol.trusted_cidrs": defaultCIDRs(),
	}, nil)
	if err != nil {
		t.Fatalf("PlanRuntimeKVPatch reset-by-default failed: %v", err)
	}
	if len(plan2.Upserts) != 0 || len(plan2.Deletes) != 1 || plan2.Deletes[0] != "runtime.listeners.proxy_protocol.trusted_cidrs" {
		t.Fatalf("expected delete on default value, got upserts=%#v deletes=%#v", plan2.Upserts, plan2.Deletes)
	}

	// Explicit resetKeys deletes the override row.
	plan3, err := PlanRuntimeKVPatch(plan.NextOverrides, nil, []string{"runtime.listeners.proxy_protocol.trusted_cidrs"})
	if err != nil {
		t.Fatalf("PlanRuntimeKVPatch resetKeys failed: %v", err)
	}
	if len(plan3.NextOverrides) != 0 || len(plan3.Deletes) != 1 {
		t.Fatalf("expected empty overrides after reset, got %#v", plan3)
	}

	// Unknown keys, invalid durations, and startup-bound violations must be rejected.
	if _, err := PlanRuntimeKVPatch(nil, map[string]any{"runtime.unknown.key": "x"}, nil); err == nil {
		t.Fatal("expected error for unknown key")
	}
	if _, err := PlanRuntimeKVPatch(nil, map[string]any{"runtime.listeners.proxy_protocol.header_timeout": "not-a-duration"}, nil); err == nil {
		t.Fatal("expected error for invalid duration")
	}
	if _, err := PlanRuntimeKVPatch(nil, map[string]any{"runtime.resource_reports.contribution_retention": "1h"}, nil); err == nil {
		t.Fatal("expected error for contributionRetention below 72h")
	}
}

func TestExtractAndDiffFromFullBootstrapConfig(t *testing.T) {
	fullValues, err := NewRuntimeValues("postgres://localhost/yaginx")
	if err != nil {
		t.Fatalf("NewRuntimeValues failed: %v", err)
	}
	section(fullValues, "acme")["email"] = "ops@example.com"
	shared, err := ExtractSharedRuntime(fullValues)
	if err != nil {
		t.Fatalf("ExtractSharedRuntime failed: %v", err)
	}
	diff, err := DiffSharedRuntimeToKV(shared)
	if err != nil {
		t.Fatalf("DiffSharedRuntimeToKV failed: %v", err)
	}
	if len(diff) != 1 || diff["runtime.acme.email"] != "ops@example.com" {
		t.Fatalf("unexpected diff from full bootstrap config: %#v", diff)
	}
}

func TestExtractAndDiffSharedRuntimeFromFullDocument(t *testing.T) {
	full, err := NewRuntimeValues("postgres://localhost/yaginx")
	if err != nil {
		t.Fatalf("NewRuntimeValues: %v", err)
	}
	section(full, "proxy")["activityTimeout"] = "10m"
	shared, err := ExtractSharedRuntime(full)
	if err != nil {
		t.Fatalf("ExtractSharedRuntime: %v", err)
	}
	diff, err := DiffSharedRuntimeToKV(shared)
	if err != nil {
		t.Fatalf("DiffSharedRuntimeToKV: %v", err)
	}
	if len(diff) != 1 || diff["runtime.proxy.activity_timeout"] != "10m" {
		t.Fatalf("unexpected diff from full runtime document: %#v", diff)
	}
}
