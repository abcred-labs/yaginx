package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type exitCodeError int

func (e exitCodeError) Error() string { return fmt.Sprintf("exit status %d", e) }
func (e exitCodeError) ExitCode() int { return int(e) }

func TestCheckReportsGitHubRelease(t *testing.T) {
	server := newServer(t, "0.1.2", time.Now().Add(-25*time.Hour), "")
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	var out bytes.Buffer
	_, available, err := runner.Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, &out)
	if err != nil || !available || !strings.Contains(out.String(), "upgrade available") {
		t.Fatalf("available=%t err=%v output=%q", available, err, out.String())
	}
}

func TestCheckUsesVersionManifestForRequestedVersion(t *testing.T) {
	server := newServer(t, "1.2.3", time.Now().Add(-25*time.Hour), "")
	defer server.Close()
	runner := testRunner(server, "1.2.2")
	var out bytes.Buffer
	_, available, err := runner.Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", TargetVersion: "1.2.3"}, &out)
	if err != nil || !available {
		t.Fatalf("available=%t err=%v output=%q", available, err, out.String())
	}
	if !strings.Contains(out.String(), "target version: 1.2.3") {
		t.Fatalf("output=%q", out.String())
	}
}

func TestCheckRejectsRequestedManifestVersionMismatch(t *testing.T) {
	server := newServer(t, "1.2.4", time.Now().Add(-25*time.Hour), "")
	defer server.Close()
	_, _, err := testRunner(server, "1.2.2").Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", TargetVersion: "1.2.3"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "does not match requested version") {
		t.Fatalf("error=%v", err)
	}
}

func TestCheckRejectsInvalidRequestedVersion(t *testing.T) {
	server := newServer(t, "1.2.3", time.Now().Add(-25*time.Hour), "")
	defer server.Close()
	_, _, err := testRunner(server, "1.2.2").Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", TargetVersion: "v1.2.3"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "strict SemVer") {
		t.Fatalf("error=%v", err)
	}
}

func TestCheckRejectsDowngradeAndInvalidMetadata(t *testing.T) {
	server := newServer(t, "0.1.0", time.Now().Add(-25*time.Hour), "")
	defer server.Close()
	if _, _, err := testRunner(server, "0.1.1").Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, io.Discard); err == nil {
		t.Fatal("downgrade accepted")
	}
	bad := newServer(t, "0.1.2", time.Now().Add(-25*time.Hour), "bad")
	defer bad.Close()
	if _, _, err := testRunner(bad, "0.1.1").Check(context.Background(), Config{ManifestURL: bad.URL + "/latest-release.json"}, io.Discard); err == nil {
		t.Fatal("invalid digest accepted")
	}
}

func TestInstallUsesSharedLockPolicy(t *testing.T) {
	server := newServer(t, "0.1.2", time.Now().Add(-time.Hour), "")
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	runner.Lock = func(_ string, _ func() error) error { return ErrLockBusy }
	var out bytes.Buffer
	if err := runner.Install(context.Background(), DefaultConfig(), &out); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("manual install error = %v, want ErrLockBusy", err)
	}
	if !strings.Contains(out.String(), ErrLockBusy.Error()) {
		t.Fatalf("lock conflict was not reported: %s", out.String())
	}
}

func TestInstallSameVersionAndDowngradeNeverInstall(t *testing.T) {
	for _, version := range []string{"0.1.1", "0.1.0"} {
		t.Run(version, func(t *testing.T) {
			server := newServer(t, version, time.Now().Add(-time.Minute), "")
			defer server.Close()
			runner := testRunner(server, "0.1.1")
			runner.Command = func(_ context.Context, name string, _ ...string) ([]byte, error) {
				if name != "dpkg-query" {
					t.Fatalf("unexpected side effect: %s", name)
				}
				return []byte("0.1.1"), nil
			}
			err := runner.Install(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, io.Discard)
			if version == "0.1.1" && err != nil || version == "0.1.0" && (err == nil || !strings.Contains(err.Error(), "downgrade")) {
				t.Fatalf("version=%s error=%v", version, err)
			}
		})
	}
}

func TestCheckFollowsHTTPSRedirectedManifest(t *testing.T) {
	release := newServer(t, "0.1.2", time.Now().Add(-time.Hour), "")
	defer release.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, release.URL+"/latest-release.json", http.StatusFound)
	}))
	defer server.Close()
	runner := testRunner(release, "0.1.1")
	if _, available, err := runner.Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, io.Discard); err != nil || !available {
		t.Fatalf("available=%t err=%v", available, err)
	}
}

func TestCheckRejectsNonHTTPSRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, "http://downgrade.example.invalid/latest-release.json", http.StatusFound)
	}))
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	if _, _, err := runner.Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, io.Discard); err == nil || !strings.Contains(err.Error(), "must use HTTPS") {
		t.Fatalf("non-HTTPS redirect err=%v", err)
	}
}

func TestCheckRejectsRedirectLoop(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, "/latest-release.json", http.StatusFound)
	}))
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	if _, _, err := runner.Check(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json"}, io.Discard); err == nil || !strings.Contains(err.Error(), "redirect limit") {
		t.Fatalf("redirect loop err=%v", err)
	}
}

type recordingDoer struct {
	requests  []string
	responses map[string]*http.Response
}

func (d *recordingDoer) Do(request *http.Request) (*http.Response, error) {
	d.requests = append(d.requests, request.URL.String())
	response, ok := d.responses[request.URL.String()]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	}
	response.Request = request
	return response, nil
}

func TestGetRewritesGitHubAndReleaseAssetRedirectsToMirrors(t *testing.T) {
	redirect := func(location string) *http.Response {
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {location}}, Body: io.NopCloser(strings.NewReader(""))}
	}
	doer := &recordingDoer{responses: map[string]*http.Response{
		"https://github-mirror.example.invalid/abcred-labs/yaginx/releases/latest/download/latest-release.json": redirect("https://github.com/abcred-labs/yaginx/releases/download/v1.2.3/latest-release.json"),
		"https://github-mirror.example.invalid/abcred-labs/yaginx/releases/download/v1.2.3/latest-release.json": redirect("https://release-assets.githubusercontent.com/github-production-release-asset/1/2?sig=abc"),
		"https://github-mirror.example.invalid/github-production-release-asset/1/2?sig=abc":                     {StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))},
	}}
	runner := &Runner{Client: doer}
	cfg := Config{Mirror: "https://github-mirror.example.invalid/"}
	response, err := runner.get(context.Background(), cfg, DefaultManifestURL)
	if err != nil {
		t.Fatalf("get err=%v requests=%q", err, doer.requests)
	}
	response.Body.Close()
	if len(doer.requests) != 3 {
		t.Fatalf("requests=%q", doer.requests)
	}
}

func TestLogMirrorsReportsConfiguredValues(t *testing.T) {
	cfg := Config{Mirror: "https://github-mirror.example.invalid"}
	var out strings.Builder
	(&Runner{}).logMirrors(cfg, &out, nil)
	if !strings.Contains(out.String(), cfg.Mirror) {
		t.Fatalf("check output %q missing %q", out.String(), cfg.Mirror)
	}
	out.Reset()
	logger := newOperationLogger(&out, "", time.Now)
	(&Runner{}).logMirrors(cfg, &out, logger)
	if !strings.Contains(out.String(), "stage=mirror.config") || !strings.Contains(out.String(), cfg.Mirror) {
		t.Fatalf("logger output = %q", out.String())
	}
	out.Reset()
	(&Runner{}).logMirrors(Config{}, &out, nil)
	if out.Len() != 0 {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestGetWithoutMirrorsUsesOriginalURLs(t *testing.T) {
	doer := &recordingDoer{responses: map[string]*http.Response{
		DefaultManifestURL: {StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))},
	}}
	response, err := (&Runner{Client: doer}).get(context.Background(), Config{}, DefaultManifestURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if len(doer.requests) != 1 || doer.requests[0] != DefaultManifestURL {
		t.Fatalf("requests=%q", doer.requests)
	}
}

func TestCheckUsesImmutableGitHubVersionManifest(t *testing.T) {
	doer := &recordingDoer{responses: map[string]*http.Response{}}
	runner := &Runner{Client: doer, GOOS: "linux", GOARCH: "amd64", Command: func(context.Context, string, ...string) ([]byte, error) { return []byte("1.2.2"), nil }}
	_, _, _ = runner.Check(context.Background(), Config{ManifestURL: DefaultManifestURL, TargetVersion: "1.2.3", Mirror: "https://github-mirror.example.invalid"}, io.Discard)
	want := "https://github-mirror.example.invalid/abcred-labs/yaginx/releases/download/v1.2.3/release-manifest-1.2.3.json"
	if len(doer.requests) != 1 || doer.requests[0] != want {
		t.Fatalf("requests=%q want %q", doer.requests, want)
	}
}

func TestValidateMirror(t *testing.T) {
	for _, value := range []string{"", "https://mirror.example.invalid", "https://mirror.example.invalid:8443/prefix/"} {
		if err := ValidateMirror(value); err != nil {
			t.Fatalf("%q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"http://mirror.example.invalid", "mirror.example.invalid", "https://user@mirror.example.invalid", "https://mirror.example.invalid/?x=1"} {
		if err := ValidateMirror(value); err == nil {
			t.Fatalf("%q accepted", value)
		}
	}
}

func TestVersionValidationRequiresStrictSemVer(t *testing.T) {
	for _, value := range []string{"0.1", "v0.1.2", "01.1.2", "0.1.2.3"} {
		if validVersion(value) {
			t.Fatalf("accepted non-strict version %q", value)
		}
	}
	if !validVersion("0.1.2") {
		t.Fatal("rejected strict SemVer")
	}
}

func TestInstallRestartsActiveServiceOnceAfterInstalling(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	var calls []string
	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				installedVersion = targetVersion
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}
	state := t.TempDir()
	if err := runner.Install(context.Background(), Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}

	if got := countCommand(calls, "systemctl restart yaginx"); got != 1 {
		t.Fatalf("restart calls=%d commands=%#v", got, calls)
	}
	installIndex := indexCommand(calls, "dpkg --force-confdef --force-confold -i")
	restartIndex := indexCommand(calls, "systemctl restart yaginx")
	if installIndex < 0 || restartIndex < 0 || installIndex > restartIndex {
		t.Fatalf("restart must follow package install: %#v", calls)
	}
}

func TestInstallSkipPreflightStillVerifiesTargetReadiness(t *testing.T) {
	for _, healthyTarget := range []bool{true, false} {
		t.Run(fmt.Sprintf("healthy-target=%t", healthyTarget), func(t *testing.T) {
			installed := "0.1.1"
			server := newInstallServer(t, "0.1.1", "0.1.2", &installed)
			defer server.Close()
			runner := testRunner(server, "0.1.1")
			runner.ReleaseRootURL = server.URL
			client := runner.Client
			var healthRequests []string
			runner.Client = upgradeHTTPDoerFunc(func(request *http.Request) (*http.Response, error) {
				if request.URL.Path == "/health/ready" {
					healthRequests = append(healthRequests, installed)
					if installed == "0.1.2" && !healthyTarget {
						return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(`{"ready":false,"reasons":["not_ready"]}`))}, nil
					}
				}
				return client.Do(request)
			})
			installs := 0
			runner.Command = func(_ context.Context, name string, _ ...string) ([]byte, error) {
				if name == "dpkg-query" {
					return []byte("0.1.1"), nil
				}
				if name == "dpkg" {
					installs++
					if installs == 1 {
						installed = "0.1.2"
					} else {
						installed = "0.1.1"
					}
				}
				return nil, nil
			}
			state := t.TempDir()
			err := runner.InstallWithOptions(context.Background(), Config{
				ManifestURL: server.URL + "/latest-release.json", StateDirectory: state,
				LockFile: filepath.Join(state, "lock"), ReadyURL: server.URL + "/health/ready",
				DownloadTimeout: time.Minute, ReadyTimeout: time.Nanosecond,
			}, InstallOptions{SkipPreflightHealth: true}, io.Discard)
			if len(healthRequests) == 0 || healthRequests[0] != "0.1.2" {
				t.Fatalf("preflight was not skipped or target was not checked: %v", healthRequests)
			}
			if healthyTarget {
				if err != nil || installs != 1 {
					t.Fatalf("healthy target failed: installs=%d err=%v", installs, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "was rolled back") || installs != 2 || installed != "0.1.1" {
				t.Fatalf("unhealthy target was not rolled back: installs=%d installed=%s err=%v", installs, installed, err)
			}
		})
	}
}

func TestInstallSkipsRestartWhenServiceIsInactive(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	var calls []string
	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				if strings.Join(args, " ") == "is-active --quiet yaginx" {
					return nil, exitCodeError(3)
				}
				return nil, fmt.Errorf("unexpected systemctl call %q", args)
			case "dpkg":
				installedVersion = targetVersion
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}
	state := t.TempDir()
	var output bytes.Buffer
	if err := runner.Install(context.Background(), Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}, &output); err != nil {
		t.Fatal(err)
	}

	if got := countCommand(calls, "systemctl restart yaginx"); got != 0 {
		t.Fatalf("inactive service restarted: %#v", calls)
	}
	if !strings.Contains(output.String(), "service was not active, restart skipped") {
		t.Fatalf("output=%q", output.String())
	}
}

func TestInstallNoRestartSkipsSystemdAndReadiness(t *testing.T) {
	server := newInstallServer(t, "0.1.1", "0.1.2", new(string))
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	runner.ReleaseRootURL = server.URL
	state := t.TempDir()
	runner.Lock = func(_ string, action func() error) error { return action() }
	runner.Command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "dpkg" && len(args) > 0 && args[0] == "--force-confdef" {
			return nil, nil
		}
		if name == "dpkg-query" {
			return []byte("0.1.1"), nil
		}
		return nil, fmt.Errorf("unexpected command %s %v", name, args)
	}
	if err := runner.InstallWithOptions(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", LockFile: filepath.Join(state, "lock"), StateDirectory: state, DownloadTimeout: time.Minute}, InstallOptions{NoRestart: true}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestInstallPackageOnlySkipsSystemdAndReadiness(t *testing.T) {
	server := newInstallServer(t, "0.1.1", "0.1.2", new(string))
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	runner.ReleaseRootURL = server.URL
	state := t.TempDir()
	runner.Lock = func(_ string, action func() error) error { return action() }
	runner.Command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "dpkg" && len(args) > 0 && args[0] == "--force-confdef" {
			return nil, nil
		}
		if name == "dpkg-query" {
			return []byte("0.1.1"), nil
		}
		return nil, fmt.Errorf("unexpected command %s %v", name, args)
	}
	if err := runner.InstallWithOptions(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", LockFile: filepath.Join(state, "lock"), StateDirectory: state, DownloadTimeout: time.Minute}, InstallOptions{PackageOnly: true}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

type upgradeHTTPDoerFunc func(*http.Request) (*http.Response, error)

func (f upgradeHTTPDoerFunc) Do(request *http.Request) (*http.Response, error) { return f(request) }

func TestInstallRejectsCorruptPackageBeforeDpkg(t *testing.T) {
	server := newInstallServer(t, "0.1.1", "0.1.2", new(string))
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	runner.ReleaseRootURL = server.URL
	client := runner.Client
	runner.Client = upgradeHTTPDoerFunc(func(request *http.Request) (*http.Response, error) {
		response, err := client.Do(request)
		if err == nil && request.URL.Path == "/yaginx_0.1.2_amd64.deb" {
			response.Body.Close()
			response.Body = io.NopCloser(strings.NewReader("bad-deb"))
			response.ContentLength = int64(len("bad-deb"))
		}
		return response, err
	})
	runner.Command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "dpkg-query" {
			return []byte("0.1.1"), nil
		}
		t.Fatalf("corrupt package must not be installed: %s %v", name, args)
		return nil, nil
	}
	state := t.TempDir()
	err := runner.InstallWithOptions(context.Background(), Config{
		ManifestURL: server.URL + "/latest-release.json", StateDirectory: state,
		LockFile: filepath.Join(state, "lock"), DownloadTimeout: time.Minute,
	}, InstallOptions{PackageOnly: true}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("corrupt package error=%v", err)
	}
}

func TestInstallMigratesDatabaseBeforeRestart(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	var calls []string
	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				installedVersion = targetVersion
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
		MigrateDatabase: func(context.Context) ([]byte, error) {
			calls = append(calls, "database migrate")
			return []byte("migration complete"), nil
		},
	}
	state := t.TempDir()
	err := runner.InstallWithOptions(context.Background(), Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}, InstallOptions{MigrateDatabase: true}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	migrateIndex := indexCommand(calls, "database migrate")
	restartIndex := indexCommand(calls, "systemctl restart yaginx")
	if migrateIndex < 0 || restartIndex < 0 || migrateIndex > restartIndex {
		t.Fatalf("migration must precede restart: %#v", calls)
	}
}

func TestInstallRollsBackPackageWithoutRestartWhenDatabaseMigrationFails(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	dpkgCalls := 0
	var calls []string
	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				dpkgCalls++
				if strings.Contains(args[len(args)-1], "rollback") {
					installedVersion = currentVersion
				}
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
		MigrateDatabase: func(context.Context) ([]byte, error) { return nil, errors.New("missing migration privilege") },
	}
	state := t.TempDir()
	err := runner.InstallWithOptions(context.Background(), Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}, InstallOptions{MigrateDatabase: true}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "database may be partially migrated") {
		t.Fatalf("error = %v, want migration warning", err)
	}
	if dpkgCalls != 2 {
		t.Fatalf("dpkg calls = %d, want candidate and rollback", dpkgCalls)
	}
	if indexCommand(calls, "systemctl restart yaginx") >= 0 {
		t.Fatalf("candidate was restarted after migration failure: %#v", calls)
	}
}

func TestInstallRollsBackWhenTargetNeverBecomesReady(t *testing.T) {
	currentVersion := "0.1.1"
	installedVersion := currentVersion
	oldPackage, newPackage := []byte("old-deb"), []byte("new-deb")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		root := "https://" + request.Host
		switch request.URL.Path {
		case "/latest-release.json":
			digest := sha256.Sum256(newPackage)
			fmt.Fprintf(w, `{"component":"yaginx","version":"0.1.2","packageUrl":"%s/yaginx_0.1.2_amd64.deb","sha256":"%x","publishedAtUtc":"%s","architecture":"amd64","gitSha":"test"}`, root, digest, time.Now().Add(-25*time.Hour).UTC().Format(time.RFC3339))
		case "/checksums-0.1.1.txt":
			digest := sha256.Sum256(oldPackage)
			fmt.Fprintf(w, "%x  yaginx_0.1.1_amd64.deb\n", digest)
		case "/yaginx_0.1.1_amd64.deb":
			_, _ = w.Write(oldPackage)
		case "/yaginx_0.1.2_amd64.deb":
			_, _ = w.Write(newPackage)
		case "/health/ready":
			if installedVersion == "0.1.0" {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprint(w, `{"ready":false,"version":"0.1.0","nodeId":"node-1","nodeStatus":"approved","reasons":["snapshot_unavailable","listeners_unavailable"]}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"ready":true,"version":"%s","nodeId":"node-1"}`, installedVersion)
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	dpkgCalls := 0
	var calls []string
	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				dpkgCalls++
				if strings.Contains(args[len(args)-1], "rollback") {
					installedVersion = currentVersion
				} else {
					installedVersion = "0.1.0"
				}
				return nil, nil
			case "journalctl":
				return []byte("candidate startup diagnostic\n"), nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}
	state := t.TempDir()
	runner.LogFile = filepath.Join(state, "upgrade.log")
	err := runner.Install(context.Background(), Config{ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state, DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Nanosecond}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "snapshot_unavailable") || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("install error = %v, want rollback result", err)
	}
	if dpkgCalls != 2 {
		t.Fatalf("dpkg calls = %d, want target and rollback", dpkgCalls)
	}
	if got := countCommand(calls, "systemctl restart yaginx"); got != 2 {
		t.Fatalf("restart calls=%d commands=%#v", got, calls)
	}
	if _, err := os.Stat(filepath.Join(state, "rollback", "yaginx_0.1.1_amd64.deb")); err != nil {
		t.Fatalf("rollback package was not persisted: %v", err)
	}
	if indexCommand(calls, "journalctl -u yaginx.service") < 0 {
		t.Fatalf("missing candidate journal capture: %#v", calls)
	}
	logs, err := os.ReadFile(runner.LogFile)
	if err != nil || !strings.Contains(string(logs), "candidate startup diagnostic") || !strings.Contains(string(logs), "snapshot_unavailable") {
		t.Fatalf("logs=%q err=%v", logs, err)
	}
}

func TestReadyIncludesNon200Diagnostics(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, `{"ready":false,"version":"0.1.432","nodeId":"node-1","nodeStatus":"approved","reasons":["snapshot_unavailable"]}`)
	}))
	defer server.Close()
	runner := &Runner{Client: server.Client()}
	ready, err := runner.ready(context.Background(), server.URL)
	if err == nil || ready.StatusCode != http.StatusServiceUnavailable || !strings.Contains(err.Error(), "snapshot_unavailable") || !strings.Contains(ready.diagnostic(), "node_status=\"approved\"") {
		t.Fatalf("ready=%+v err=%v", ready, err)
	}
}

func TestRestartReadinessRejectsChangedKnownNodeIdentity(t *testing.T) {
	installed := "0.1.2"
	server := newInstallServer(t, "0.1.1", installed, &installed)
	defer server.Close()
	runner := testRunner(server, "0.1.1")
	runner.Command = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	err := runner.restartAndWait(context.Background(), Config{
		ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Nanosecond,
	}, installed, "original-node", nil)
	if err == nil || !strings.Contains(err.Error(), `node_id="node-1"`) {
		t.Fatalf("changed node identity was accepted: %v", err)
	}
}

func TestJournalTimestampUsesJournalctlFormat(t *testing.T) {
	value := time.Date(2026, 9, 14, 12, 21, 3, 0, time.FixedZone("CST", 8*60*60))
	if got, want := journalTimestamp(value), "2026-09-14 04:21:03 UTC"; got != want {
		t.Fatalf("journal timestamp=%q, want %q", got, want)
	}
}

func newInstallServer(t *testing.T, currentVersion, targetVersion string, installedVersion *string) *httptest.Server {
	t.Helper()
	oldPackage := []byte("old-deb")
	newPackage := []byte("new-deb")
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		root := "https://" + request.Host
		switch request.URL.Path {
		case "/latest-release.json":
			digest := sha256.Sum256(newPackage)
			fmt.Fprintf(w, `{"component":"yaginx","version":"%s","packageUrl":"%s/yaginx_%s_amd64.deb","sha256":"%x","publishedAtUtc":"%s","architecture":"amd64","gitSha":"test"}`, targetVersion, root, targetVersion, digest, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339))
		case "/checksums-" + currentVersion + ".txt":
			digest := sha256.Sum256(oldPackage)
			fmt.Fprintf(w, "%x  yaginx_%s_amd64.deb\n", digest, currentVersion)
		case "/yaginx_" + currentVersion + "_amd64.deb":
			_, _ = w.Write(oldPackage)
		case "/yaginx_" + targetVersion + "_amd64.deb":
			_, _ = w.Write(newPackage)
		case "/health/ready":
			_, _ = fmt.Fprintf(w, `{"ready":true,"version":"%s","nodeId":"node-1"}`, *installedVersion)
		default:
			http.NotFound(w, request)
		}
	}))
	return server
}

func countCommand(calls []string, want string) int {
	count := 0
	for _, call := range calls {
		if call == want {
			count++
		}
	}
	return count
}

func indexCommand(calls []string, prefix string) int {
	for index, call := range calls {
		if strings.HasPrefix(call, prefix) {
			return index
		}
	}
	return -1
}

func newServer(t *testing.T, version string, published time.Time, checksum string) *httptest.Server {
	t.Helper()
	data := []byte("deb")
	digest := sha256.Sum256(data)
	if checksum != "" {
		digest = [32]byte{}
	}
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/release.deb", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) })
	manifest := func(w http.ResponseWriter, _ *http.Request) {
		value := hex.EncodeToString(digest[:])
		if checksum != "" {
			value = checksum
		}
		fmt.Fprintf(w, `{"component":"yaginx","version":"%s","packageUrl":"https://github.com/abcred-labs/yaginx/releases/latest/download/yaginx_%s_amd64.deb","sha256":"%s","publishedAtUtc":"%s","architecture":"amd64","gitSha":"test"}`, version, version, value, published.UTC().Format(time.RFC3339))
	}
	mux.HandleFunc("/latest-release.json", manifest)
	mux.HandleFunc("/release-manifest-1.2.3.json", manifest)
	server = httptest.NewTLSServer(mux)
	return server
}
func testRunner(server *httptest.Server, current string) *Runner {
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Runner{Client: client, GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now, ReleaseRootURL: "https://github.com/abcred-labs/yaginx/releases/latest/download", Lock: func(_ string, action func() error) error { return action() }, Command: func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name == "dpkg-query" {
			return []byte(current), nil
		}
		return nil, fmt.Errorf("unexpected %s", name)
	}}
}

func TestGetFollowsPermanentAndTemporaryRedirectStatuses(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		doer := &recordingDoer{responses: map[string]*http.Response{
			DefaultManifestURL: {StatusCode: status, Header: http.Header{"Location": {"https://github.com/abcred-labs/yaginx/releases/download/v1.2.3/latest-release.json"}}, Body: io.NopCloser(strings.NewReader(""))},
			"https://github.com/abcred-labs/yaginx/releases/download/v1.2.3/latest-release.json": {StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))},
		}}
		response, err := (&Runner{Client: doer}).get(context.Background(), Config{}, DefaultManifestURL)
		if err != nil {
			t.Fatalf("status %d: %v", status, err)
		}
		response.Body.Close()
		if len(doer.requests) != 2 {
			t.Fatalf("status %d requests=%q", status, doer.requests)
		}
	}
}

func TestFindChecksumAcceptsBareAndAbsolutePaths(t *testing.T) {
	const digest = "fe2f3be58094e1dd1f2d6ee5e18fbbbbb7dab7677f840181944e0f2abf9b5283"
	for name, body := range map[string]string{
		"bare":     digest + "  yaginx_0.3.0_amd64.deb\n",
		"absolute": "1edb4b847d901e8c818258e58e0a0db6aeaf411bac612d4583adb91655c6e993  /home/runner/work/yaginx/artifacts/0.3.0/install-yaginx.sh\n" + digest + "  /home/runner/work/yaginx/artifacts/0.3.0/yaginx_0.3.0_amd64.deb\n",
		"binary":   digest + " *yaginx_0.3.0_amd64.deb\n",
	} {
		got, ok := findChecksum(body, "yaginx_0.3.0_amd64.deb")
		if !ok || got != digest {
			t.Fatalf("%s: got %q ok=%v", name, got, ok)
		}
	}
	if _, ok := findChecksum("abc  yaginx_0.3.0_amd64.deb\n", "yaginx_0.3.0_amd64.deb"); ok {
		t.Fatal("malformed digest must not match")
	}
	if _, ok := findChecksum(digest+"  yaginx-core_0.3.0_amd64.deb\n", "yaginx_0.3.0_amd64.deb"); ok {
		t.Fatal("different package must not match")
	}
}

func TestFormatProgressReportsPercentSpeedAndETA(t *testing.T) {
	got := formatProgress(1024*100, 1024*400, 10*time.Second)
	for _, want := range []string{"percent=25.0%", "speed=10KB/s", "eta=30s", "elapsed=10s"} {
		if !strings.Contains(got, want) {
			t.Fatalf("progress %q missing %q", got, want)
		}
	}
	if unknown := formatProgress(2048, -1, 2*time.Second); strings.Contains(unknown, "percent") || strings.Contains(unknown, "eta") {
		t.Fatalf("unknown length must omit percent and eta: %q", unknown)
	}
}

func TestCandidatePackagePreservedOnFailureAndReusedOnRetry(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	var downloadCount atomic.Int32
	baseClient := server.Client()
	countingClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, "/yaginx_"+targetVersion+"_amd64.deb") {
				if downloadCount.Add(1) > 1 {
					return nil, errors.New("unexpected second download of cached candidate")
				}
			}
			return baseClient.Transport.RoundTrip(req)
		}),
	}

	failDpkg := true
	runner := &Runner{
		Client: countingClient, GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				if failDpkg && !strings.Contains(args[len(args)-1], "rollback") {
					return []byte("dpkg transient failure"), errors.New("exit status 1")
				}
				installedVersion = targetVersion
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}
	state := t.TempDir()
	cfg := Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}
	if err := runner.InstallWithOptions(context.Background(), cfg, InstallOptions{}, io.Discard); err == nil {
		t.Fatal("first upgrade unexpectedly succeeded")
	}
	cachedPath := filepath.Join(state, "candidate", "yaginx_"+targetVersion+"_amd64.deb")
	if _, err := os.Stat(cachedPath); err != nil {
		t.Fatalf("expected cached candidate package after failed upgrade: %v", err)
	}

	failDpkg = false
	var retryOut strings.Builder
	if err := runner.InstallWithOptions(context.Background(), cfg, InstallOptions{}, &retryOut); err != nil {
		t.Fatalf("retry upgrade failed: %v", err)
	}
	if downloadCount.Load() != 1 {
		t.Fatalf("candidate download count = %d, want 1", downloadCount.Load())
	}
	if !strings.Contains(retryOut.String(), "stage=candidate.cache") {
		t.Fatalf("expected candidate.cache log on retry, got: %s", retryOut.String())
	}
	if _, err := os.Stat(cachedPath); !os.IsNotExist(err) {
		t.Fatalf("expected cached candidate package to be removed after successful upgrade, stat err=%v", err)
	}
}

func TestCorruptCachedCandidateIsRedownloaded(t *testing.T) {
	const currentVersion = "0.1.1"
	const targetVersion = "0.1.2"
	installedVersion := currentVersion
	server := newInstallServer(t, currentVersion, targetVersion, &installedVersion)
	defer server.Close()

	state := t.TempDir()
	cachedDir := filepath.Join(state, "candidate")
	if err := os.MkdirAll(cachedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cachedPath := filepath.Join(cachedDir, "yaginx_"+targetVersion+"_amd64.deb")
	if err := os.WriteFile(cachedPath, []byte("corrupted-partial-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &Runner{
		Client: server.Client(), GOOS: "linux", GOARCH: "amd64", Geteuid: func() int { return 0 }, Now: time.Now,
		ReleaseRootURL: server.URL, Lock: func(_ string, action func() error) error { return action() },
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "dpkg-query":
				return []byte(currentVersion), nil
			case "systemctl":
				return nil, nil
			case "dpkg":
				installedVersion = targetVersion
				return nil, nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}
	cfg := Config{
		ManifestURL: server.URL + "/latest-release.json", LockFile: state + "/upgrade.lock", StateDirectory: state,
		DownloadTimeout: time.Minute, ReadyURL: server.URL + "/health/ready", ReadyTimeout: time.Second,
	}
	if err := runner.InstallWithOptions(context.Background(), cfg, InstallOptions{}, io.Discard); err != nil {
		t.Fatalf("upgrade with corrupt cache failed: %v", err)
	}
	if _, err := os.Stat(cachedPath); !os.IsNotExist(err) {
		t.Fatalf("expected candidate package to be removed after successful upgrade, stat err=%v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
