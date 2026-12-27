package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"yaginx-gateway/internal/auth"
	"yaginx-gateway/internal/management"
)

type minimalCoreStore struct {
	Store
}

func testAuthKeys(t *testing.T) (auth.Keys, string) {
	t.Helper()
	keys := auth.Keys{
		Issuer:   "Yaginx Proxy Server",
		Audience: "Yaingx Clients",
		Current:  []byte("0123456789abcdef0123456789abcdef"),
		Session:  10 * time.Minute,
	}
	token, err := keys.IssueIdentity("1", "admin@example.com", "admin@example.com", "", time.Now().UTC())
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return keys, token
}

func TestCapabilitiesAndOptionalFeature501Contract(t *testing.T) {
	keys, token := testAuthKeys(t)
	liteCaps := management.DefaultSQLiteCapabilities()
	handler := New(Options{
		Store:        minimalCoreStore{},
		Capabilities: &liteCaps,
		Keys:         keys,
	})

	// Unauthenticated capabilities request must be rejected with 401.
	req := httptest.NewRequest(http.MethodGet, "/api/system/capabilities", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated capabilities status=%d want 401", rec.Code)
	}

	// Authenticated capabilities request returns SQLite capabilities.
	req = httptest.NewRequest(http.MethodGet, "/api/system/capabilities", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated capabilities status=%d body=%s", rec.Code, rec.Body.String())
	}
	var capEnv struct {
		Code int                           `json:"code"`
		Data management.SystemCapabilities `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &capEnv); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if capEnv.Code != 200 || capEnv.Data.StorageDriver != "sqlite" || !capEnv.Data.Features.MigrateToPostgres || capEnv.Data.Features.Analytics {
		t.Fatalf("unexpected capabilities payload: %+v", capEnv)
	}

	// Disabled optional endpoints must return numeric code 501 + FEATURE_REQUIRES_POSTGRES.
	for _, tc := range []struct {
		method string
		path   string
		auth   bool
	}{
		{http.MethodPost, "/api/node/register", false},
		{http.MethodPost, "/api/node/heartbeat", false},
		{http.MethodPost, "/api/gateway_node/search", true},
		{http.MethodPost, "/api/request_history/search", true},
		{http.MethodPost, "/api/analytics/overview", true},
		{http.MethodGet, "/api/diagnostics/database", true},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
		if tc.auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("%s %s status=%d want 501 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		var env management.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s %s decode envelope: %v", tc.method, tc.path, err)
		}
		if env.Code != http.StatusNotImplemented {
			t.Fatalf("%s %s env.Code=%d want 501", tc.method, tc.path, env.Code)
		}
		if env.ErrMsg == nil || *env.ErrMsg != management.FeatureRequiresPostgresReason {
			t.Fatalf("%s %s env.ErrMsg=%v want %s", tc.method, tc.path, env.ErrMsg, management.FeatureRequiresPostgresReason)
		}
	}

	// Diagnostics overview degrades cleanly to single-node healthy summary.
	req = httptest.NewRequest(http.MethodGet, "/api/diagnostics/overview", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnostics overview status=%d body=%s", rec.Code, rec.Body.String())
	}

	// MCP handler with nil store returns an empty tool list without panicking.
	mcp := management.MCPHandler(nil, func(context.Context, string) bool { return true })
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	mcpReq.Header.Set("Authorization", "Bearer test-token")
	mcpRec := httptest.NewRecorder()
	mcp.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("mcp tools/list status=%d body=%s", mcpRec.Code, mcpRec.Body.String())
	}
	var mcpResp struct {
		Result struct {
			Tools []any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(mcpRec.Body.Bytes(), &mcpResp); err != nil {
		t.Fatalf("decode mcp response: %v", err)
	}
	if len(mcpResp.Result.Tools) != 0 {
		t.Fatalf("expected empty tools in Lite Mode, got %#v", mcpResp.Result.Tools)
	}
}
