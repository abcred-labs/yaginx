package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSOCLISQLiteLifecycle(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.ToSlash(filepath.Join(dir, "yaginx.db"))
	cfgPath := filepath.Join(dir, "config.json")
	cfgJSON := `{"configVersion":1,"storage":{"driver":"sqlite","sqlitePath":"` + dbPath + `"}}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"database", "init", "--config", cfgPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("database init failed (%d): %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()

	// 1. Default show includes built-in disabled feinian-ids preset.
	code := Run(context.Background(), []string{"sso", "show", "--config", cfgPath, "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sso show failed (%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"feinian-ids"`) || !strings.Contains(stdout.String(), `"https://ids.feinian.net"`) {
		t.Fatalf("expected default feinian-ids preset, got: %s", stdout.String())
	}

	// 2. Configure default feinian-ids + add custom provider.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{
		"sso", "configure", "--config", cfgPath,
		"--enabled=true", "--client-id", "yaginx-console",
		"--login-mode", "device", "--allowed-emails", "ops@example.test",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sso configure feinian-ids failed (%d): %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{
		"sso", "configure", "--config", cfgPath,
		"--id", "keycloak", "--provider-name", "Corp Keycloak",
		"--issuer", "https://auth.example.test/realms/ops",
		"--client-id", "yaginx-kc", "--login-mode", "device",
		"--allowed-roles", "gateway-admin", "--enabled=true",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sso configure custom failed (%d): %s", code, stderr.String())
	}

	// 3. Disable and delete custom provider.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"sso", "disable", "--config", cfgPath, "--id", "keycloak"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sso disable failed (%d): %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"sso", "delete", "--config", cfgPath, "--id", "keycloak"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sso delete failed (%d): %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"sso", "show", "--config", cfgPath, "--json"}, &stdout, &stderr)
	if code != 0 || strings.Contains(stdout.String(), `"keycloak"`) || !strings.Contains(stdout.String(), `"yaginx-console"`) {
		t.Fatalf("unexpected final show output (%d): %s %s", code, stdout.String(), stderr.String())
	}
}
