package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yaginx-gateway/internal/management"
)

type stubRuntimeStore struct {
	patchReq   management.RuntimeSettingPatchRequest
	restarted  bool
	settingOut *management.RuntimeSetting
	statusOut  management.RuntimeSettingStatus
}

func (s *stubRuntimeStore) GetSMTP(context.Context) (*management.SMTPSettings, error) { return nil, nil }
func (s *stubRuntimeStore) SetSMTP(context.Context, management.SMTPSettings) error    { return nil }
func (s *stubRuntimeStore) TestSMTP(context.Context, string) error                    { return nil }
func (s *stubRuntimeStore) GetRuntimeSetting(context.Context) (*management.RuntimeSetting, error) {
	return s.settingOut, nil
}
func (s *stubRuntimeStore) SetRuntimeSetting(context.Context, management.RuntimeSettingUpsertRequest) (*management.RuntimeSetting, error) {
	return s.settingOut, nil
}
func (s *stubRuntimeStore) PatchRuntimeSettings(_ context.Context, req management.RuntimeSettingPatchRequest) (*management.RuntimeSetting, error) {
	s.patchReq = req
	return s.settingOut, nil
}
func (s *stubRuntimeStore) RestartRuntimeNodes(context.Context) (management.RuntimeSettingStatus, error) {
	s.restarted = true
	return s.statusOut, nil
}
func (s *stubRuntimeStore) RuntimeSettingStatus(context.Context) (management.RuntimeSettingStatus, error) {
	return s.statusOut, nil
}

func TestPatchRuntimeAndRestartHandlers(t *testing.T) {
	store := &stubRuntimeStore{
		settingOut: &management.RuntimeSetting{Revision: 5, ApplyMode: "restart"},
		statusOut:  management.RuntimeSettingStatus{Revision: 5, PendingRestart: true, ApplyMode: "restart"},
	}
	handler := Handler{Store: store, BodyMax: 1 << 20}

	// Empty patch rejected with 400 Bad Request
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/system_setting/runtime", strings.NewReader(`{}`))
	handler.PatchRuntime(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty patch, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Valid patch forwarded
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPatch, "/api/system_setting/runtime", strings.NewReader(`{"values":{"runtime.proxy.activity_timeout":"10m"},"resetKeys":["runtime.acme.email"],"restart":false}`))
	handler.PatchRuntime(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if store.patchReq.Values["runtime.proxy.activity_timeout"] != "10m" || len(store.patchReq.ResetKeys) != 1 || store.patchReq.Restart {
		t.Fatalf("unexpected patch request: %#v", store.patchReq)
	}

	// Restart endpoint
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/system_setting/runtime/restart", nil)
	handler.RestartRuntime(rec, req)
	if rec.Code != http.StatusOK || !store.restarted {
		t.Fatalf("restart status=%d restarted=%t body=%s", rec.Code, store.restarted, rec.Body.String())
	}
}

func TestEnsureCurrentClientAllowed(t *testing.T) {
	request := httptest.NewRequest("POST", "/api/system_setting/runtime", nil)
	request.RemoteAddr = "203.0.113.24:44321"
	document := map[string]any{"management": map[string]any{"allowedCIDRs": []any{"203.0.113.0/24"}}}
	if err := ensureCurrentClientAllowed(request, document); err != nil {
		t.Fatalf("current client should be allowed: %v", err)
	}
	document["management"].(map[string]any)["allowedCIDRs"] = []any{"192.0.2.0/24"}
	if err := ensureCurrentClientAllowed(request, document); err == nil {
		t.Fatal("save that excludes current client was accepted")
	}
}

func TestEnsureCurrentClientAllowedSupportsIPv6(t *testing.T) {
	request := httptest.NewRequest("POST", "/api/system_setting/runtime", nil)
	request.RemoteAddr = "[2001:db8::24]:44321"
	document := map[string]any{"management": map[string]any{"allowedCIDRs": []any{"2001:db8::/64"}}}
	if err := ensureCurrentClientAllowed(request, document); err != nil {
		t.Fatalf("current IPv6 client should be allowed: %v", err)
	}
}
