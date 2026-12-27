package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/repository"
)

func reserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve tcp port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestSQLiteLiteModeCLIAndRuntimeEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "yaginx.db")
	cfgPath := filepath.Join(tmp, "config.json")
	identityFile := filepath.Join(tmp, "identity.json")
	snapshotFile := filepath.Join(tmp, "snapshot.bin")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "lite-ok")
		_, _ = w.Write([]byte("hello-from-lite-upstream"))
	}))
	defer upstream.Close()

	httpPort := reserveFreeTCPPort(t)
	proxyHTTPPort := reserveFreeTCPPort(t)
	httpsPort := reserveFreeTCPPort(t)
	proxyHTTPSPort := reserveFreeTCPPort(t)
	mgmtPort := reserveFreeTCPPort(t)

	values, err := config.NewSQLiteRuntimeValues(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteRuntimeValues: %v", err)
	}
	values["node"] = map[string]any{
		"identityFile": identityFile,
		"snapshotFile": snapshotFile,
	}
	values["ports"] = map[string]any{
		"bindAddress": "127.0.0.1",
		"http":        float64(httpPort),
		"proxyHttp":   float64(proxyHTTPPort),
		"https":       float64(httpsPort),
		"proxyHttps":  float64(proxyHTTPSPort),
		"management":  float64(mgmtPort),
	}
	values["listeners"] = map[string]any{
		"http3": map[string]any{"enabled": false, "maxIdleTimeout": "30s"},
		"proxyProtocol": map[string]any{
			"headerTimeout":            "30s",
			"trustedCIDRs":             []any{"127.0.0.1/32"},
			"requiredOnProxyListeners": true,
		},
	}
	values["acme"] = map[string]any{"enabled": false}
	if err := config.SaveRuntime(cfgPath, values); err != nil {
		t.Fatalf("SaveRuntime: %v", err)
	}

	// 1. CLI: database status -> init -> status -> doctor --check-db -> serve --validate
	var out, errOut bytes.Buffer
	if code := Run(ctx, []string{"database", "status", "--config", cfgPath}, &out, &errOut); code != 0 || out.String() != "uninitialized\n" {
		t.Fatalf("database status before init code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Run(ctx, []string{"database", "init", "--config", cfgPath}, &out, &errOut); code != 0 {
		t.Fatalf("database init code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Run(ctx, []string{"doctor", "--check-db", "--config", cfgPath}, &out, &errOut); code != 0 {
		t.Fatalf("doctor --check-db code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Run(ctx, []string{"serve", "--validate", "--config", cfgPath}, &out, &errOut); code != 0 {
		t.Fatalf("serve --validate code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// Seed an admin account directly so we can authenticate against the live management port.
	db, err := database.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	if err := repository.NewSQLite(db).CreateInitialAccount(ctx, "admin@example.com", "strong-pass-123"); err != nil {
		db.Close()
		t.Fatalf("CreateInitialAccount: %v", err)
	}
	_ = db.Close()

	// 2. Start Lite Mode server in background.
	serveCtx, stopServe := context.WithCancel(ctx)
	done := make(chan int, 1)
	go func() {
		done <- Run(serveCtx, []string{"serve", "--config", cfgPath}, io.Discard, io.Discard)
	}()
	t.Cleanup(func() {
		stopServe()
		<-done
	})

	mgmtBase := fmt.Sprintf("http://127.0.0.1:%d", mgmtPort)
	waitReady(t, mgmtBase+"/health/ready")

	// 3. Login via management API & verify /api/system/capabilities.
	loginResp := postJSON(t, mgmtBase+"/api/account/login", "", map[string]any{
		"email":    "admin@example.com",
		"password": "strong-pass-123",
	})
	var loginEnv struct {
		Code int                   `json:"code"`
		Data management.LoginResult `json:"data"`
	}
	if err := json.Unmarshal(loginResp, &loginEnv); err != nil || loginEnv.Code != 200 || loginEnv.Data.Token == "" {
		t.Fatalf("login failed: %s", string(loginResp))
	}
	token := loginEnv.Data.Token

	capReq, _ := http.NewRequest(http.MethodGet, mgmtBase+"/api/system/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer "+token)
	capRes, err := http.DefaultClient.Do(capReq)
	if err != nil {
		t.Fatalf("capabilities request: %v", err)
	}
	capBody, _ := io.ReadAll(capRes.Body)
	capRes.Body.Close()
	if capRes.StatusCode != http.StatusOK {
		t.Fatalf("capabilities status=%d body=%s", capRes.StatusCode, string(capBody))
	}
	var capEnv struct {
		Data management.SystemCapabilities `json:"data"`
	}
	_ = json.Unmarshal(capBody, &capEnv)
	if capEnv.Data.StorageDriver != "sqlite" || !capEnv.Data.Features.MigrateToPostgres || capEnv.Data.Features.Analytics {
		t.Fatalf("unexpected capabilities: %+v", capEnv.Data)
	}

	// 4. Create website via management API -> triggers in-process hot reload -> proxy forwards traffic!
	upsertResp := postJSON(t, mgmtBase+"/api/website/upsert", token, map[string]any{
		"name":               "LiteSite",
		"defaultHost":        "lite.example.test",
		"defaultDestination": upstream.URL,
		"hosts":              []string{"lite.example.test"},
		"hostBindings": []map[string]any{
			{"hostname": "lite.example.test", "enabled": true, "role": "primary", "accessMode": "proxy"},
		},
	})
	var upsertEnv struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(upsertResp, &upsertEnv); err != nil || upsertEnv.Code != 200 {
		t.Fatalf("website upsert failed: %s", string(upsertResp))
	}

	// Wait for debounced hot reload and verify HTTP proxy forwards to upstream.
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d/", httpPort)
	var proxiedBody string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, proxyURL, nil)
		req.Host = "lite.example.test"
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && string(b) == "hello-from-lite-upstream" {
				proxiedBody = string(b)
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if proxiedBody != "hello-from-lite-upstream" {
		t.Fatalf("proxy did not hot-reload LiteSite in time; last body=%q", proxiedBody)
	}

	// 5. Verify config.json retained storage.driver=sqlite after MigrateFileToBootstrap.
	reloadedCfg, err := config.LoadRuntime(cfgPath)
	if err != nil || !reloadedCfg.IsSQLite() || reloadedCfg.SQLitePath() != dbPath {
		rawCfg, _ := os.ReadFile(cfgPath)
		t.Fatalf("config after bootstrap lost sqlite storage: err=%v cfg=%s", err, string(rawCfg))
	}
}

func waitReady(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("server did not become ready at %s", url)
}

func postJSON(t *testing.T, url, token string, payload any) []byte {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return body
}
