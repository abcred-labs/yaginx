package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"yaginx-gateway/internal/config"
)

func TestParseServeSettingsAcceptsThreeDayContributionRetention(t *testing.T) {
	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["resourceReports"].(map[string]any)["contributionRetention"] = "72h"
	if _, err := parseServeSettings(config.RuntimeDocument{Values: values}); err != nil {
		t.Fatalf("parse 72h contribution retention: %v", err)
	}
}

func TestParseServeSettingsRejectsContributionRetentionBelowThreeDays(t *testing.T) {
	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["resourceReports"].(map[string]any)["contributionRetention"] = "71h"
	if _, err := parseServeSettings(config.RuntimeDocument{Values: values}); err == nil {
		t.Fatal("parse accepted contribution retention below 72h")
	}
}

func TestParseServeSettingsRejectsContributionRetentionAboveOneYear(t *testing.T) {
	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["resourceReports"].(map[string]any)["contributionRetention"] = "8761h"
	if _, err := parseServeSettings(config.RuntimeDocument{Values: values}); err == nil {
		t.Fatal("parse accepted contribution retention above 8760h")
	}
}

func TestResolveACMEKeyValueBaseURLFallsBackToLocalOnValidationError(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["acme"].(map[string]any)["keyValueEndpointURL"] = server.URL
	values["ports"].(map[string]any)["bindAddress"] = "0.0.0.0"
	values["ports"].(map[string]any)["management"] = float64(29090)

	var fallbackErr error
	got, err := resolveACMEKeyValueBaseURL(
		context.Background(),
		config.RuntimeDocument{Values: values},
		"cluster-1",
		"node-1",
		2*time.Second,
		nil,
		func(e error) { fallbackErr = e },
	)
	if err != nil {
		t.Fatalf("resolveACMEKeyValueBaseURL returned unexpected error: %v", err)
	}
	if got != "http://127.0.0.1:29090" {
		t.Fatalf("got %q, want %q", got, "http://127.0.0.1:29090")
	}
	if fallbackErr == nil {
		t.Fatal("expected onFallback callback to be invoked on HTTP 404")
	}
}

func TestResolveACMEKeyValueBaseURLUsesValidRemoteEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/identity" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"service":   "yaginx",
			"clusterId": "cluster-1",
			"nodeId":    "node-2",
		})
	}))
	defer server.Close()

	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["acme"].(map[string]any)["keyValueEndpointURL"] = server.URL

	fallbackCalled := false
	got, err := resolveACMEKeyValueBaseURL(
		context.Background(),
		config.RuntimeDocument{Values: values},
		"cluster-1",
		"node-1",
		2*time.Second,
		nil,
		func(error) { fallbackCalled = true },
	)
	if err != nil {
		t.Fatalf("resolveACMEKeyValueBaseURL returned unexpected error: %v", err)
	}
	if got != server.URL {
		t.Fatalf("got %q, want %q", got, server.URL)
	}
	if fallbackCalled {
		t.Fatal("onFallback should not be called for a valid peer endpoint")
	}
}

func TestResolveACMEKeyValueBaseURLUsesLocalWhenUnconfigured(t *testing.T) {
	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["ports"].(map[string]any)["bindAddress"] = " [::1] "
	values["ports"].(map[string]any)["management"] = float64(29090)

	fallbackCalled := false
	got, err := resolveACMEKeyValueBaseURL(
		context.Background(),
		config.RuntimeDocument{Values: values},
		"cluster-1",
		"node-1",
		0,
		nil,
		func(error) { fallbackCalled = true },
	)
	if err != nil {
		t.Fatalf("resolveACMEKeyValueBaseURL returned unexpected error: %v", err)
	}
	if got != "http://[::1]:29090" {
		t.Fatalf("got %q, want %q", got, "http://[::1]:29090")
	}
	if fallbackCalled {
		t.Fatal("onFallback should not be called when keyValueEndpointURL is empty")
	}
}

func TestResolveACMEKeyValueBaseURLPropagatesCanceledContext(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	values, err := config.NewRuntimeValues("postgres://test@127.0.0.1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	values["acme"].(map[string]any)["keyValueEndpointURL"] = server.URL + "/"

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	fallbackCalled := false
	if _, err := resolveACMEKeyValueBaseURL(
		canceledCtx,
		config.RuntimeDocument{Values: values},
		"cluster-1",
		"node-1",
		0,
		nil,
		func(error) { fallbackCalled = true },
	); err == nil {
		t.Fatal("expected canceled context to return error instead of falling back")
	}
	if fallbackCalled {
		t.Fatal("onFallback should not be called when context is canceled")
	}
}
