package acmeadmin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/management/webdomain"
)

type stubStore struct {
	retryDomain string
	retryErr    error
}

func (s stubStore) SearchACMEOrders(context.Context, int, int, string, string, bool) (management.ACMEOrderPage, error) {
	return management.ACMEOrderPage{}, nil
}

func (s stubStore) SearchACMEOrderLogs(context.Context, management.ID, management.PageRequest) (management.ACMEOrderLogPage, error) {
	return management.ACMEOrderLogPage{}, nil
}

func (s stubStore) CancelACMEOrder(context.Context, management.ID) error {
	return nil
}

func (s stubStore) RetryACMEOrderForOperator(context.Context, management.ID) (string, error) {
	return s.retryDomain, s.retryErr
}

type stubACME struct {
	called chan string
	result webdomain.ACMERequestResult
	err    error
}

func (s stubACME) RequestNow(_ context.Context, domainName string, _ bool) (webdomain.ACMERequestResult, error) {
	s.called <- domainName
	return s.result, s.err
}

func (s stubACME) Status(context.Context, string) (webdomain.ACMEStatusResult, error) {
	return webdomain.ACMEStatusResult{}, nil
}

func (s stubACME) Preflight(context.Context, string) (webdomain.ACMEPreflightResult, error) {
	return webdomain.ACMEPreflightResult{}, nil
}

func TestRetryTriggersACMERequestNow(t *testing.T) {
	acmeStub := stubACME{
		called: make(chan string, 1),
		result: webdomain.ACMERequestResult{Status: "issued"},
	}
	h := Handler{
		Store: stubStore{retryDomain: "myagent.feinian.net"},
		ACME:  acmeStub,
	}

	req := httptest.NewRequest(http.MethodPost, "/api/acme/orders/retry", bytes.NewBufferString(`{"id":"239"}`))
	rec := httptest.NewRecorder()
	h.Retry(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	select {
	case got := <-acmeStub.called:
		if got != "myagent.feinian.net" {
			t.Fatalf("expected domain myagent.feinian.net, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected ACME.RequestNow to be called asynchronously")
	}
}

func TestRetryEdgeCases(t *testing.T) {
	t.Run("invalid json returns 400", func(t *testing.T) {
		h := Handler{Store: stubStore{}}
		req := httptest.NewRequest(http.MethodPost, "/api/acme/orders/retry", bytes.NewBufferString(`{`))
		rec := httptest.NewRecorder()
		h.Retry(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("store error returns 500 without triggering ACME", func(t *testing.T) {
		acmeStub := stubACME{called: make(chan string, 1)}
		h := Handler{
			Store: stubStore{retryErr: errors.New("ACME order cannot be retried")},
			ACME:  acmeStub,
		}
		req := httptest.NewRequest(http.MethodPost, "/api/acme/orders/retry", bytes.NewBufferString(`{"id":"239"}`))
		rec := httptest.NewRecorder()
		h.Retry(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
		select {
		case got := <-acmeStub.called:
			t.Fatalf("unexpected ACME trigger for %q", got)
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("nil ACME still succeeds", func(t *testing.T) {
		h := Handler{Store: stubStore{retryDomain: "myagent.feinian.net"}}
		req := httptest.NewRequest(http.MethodPost, "/api/acme/orders/retry", bytes.NewBufferString(`{"id":"239"}`))
		rec := httptest.NewRecorder()
		h.Retry(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("disabled ACME result logs error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(io.Writer(&logBuf), nil))
		acmeStub := stubACME{
			called: make(chan string, 1),
			result: webdomain.ACMERequestResult{Status: "disabled"},
		}
		h := Handler{
			Store:  stubStore{retryDomain: "myagent.feinian.net"},
			ACME:   acmeStub,
			Logger: logger,
		}
		req := httptest.NewRequest(http.MethodPost, "/api/acme/orders/retry", bytes.NewBufferString(`{"id":"239"}`))
		rec := httptest.NewRecorder()
		h.Retry(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		select {
		case <-acmeStub.called:
		case <-time.After(2 * time.Second):
			t.Fatal("expected ACME.RequestNow call")
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && !strings.Contains(logBuf.String(), "status=disabled") {
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(logBuf.String(), "status=disabled") {
			t.Fatalf("expected disabled log entry, got %q", logBuf.String())
		}
	})
}
