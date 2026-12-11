package acmeadmin

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/management/webdomain"
)

type Store interface {
	SearchACMEOrders(context.Context, int, int, string, string, bool) (management.ACMEOrderPage, error)
	SearchACMEOrderLogs(context.Context, management.ID, management.PageRequest) (management.ACMEOrderLogPage, error)
	CancelACMEOrder(context.Context, management.ID) error
	RetryACMEOrderForOperator(context.Context, management.ID) (string, error)
}
type Handler struct {
	Store   Store
	BodyMax int64
	ACME    webdomain.ACME
	Logger  *slog.Logger
	Logs    interface {
		SearchSystemErrors(context.Context, management.SystemErrorSearchQuery) (management.SystemErrorPage, error)
	}
}

func (h Handler) Routes(r chi.Router) {
	r.Get("/acme/orders", h.Search)
	r.Get("/acme/orders/{id}/logs", h.OrderLogs)
	r.Post("/acme/logs", h.LogsSearch)
	r.Post("/acme/orders/cancel", h.Cancel)
	r.Post("/acme/orders/retry", h.Retry)
}

func (h Handler) OrderLogs(w http.ResponseWriter, r *http.Request) {
	id, err := management.ParseID(chi.URLParam(r, "id"))
	if err != nil {
		management.Fail(w, http.StatusBadRequest, "invalid order id")
		return
	}
	page, err := management.ParsePageQuery(r)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, management.RequestError(err))
		return
	}
	out, err := h.Store.SearchACMEOrderLogs(r.Context(), id, page)
	management.RespondStore(w, out, err)
}

func (h Handler) LogsSearch(w http.ResponseWriter, r *http.Request) {
	if h.Logs == nil {
		management.Fail(w, http.StatusNotImplemented, "ACME logs unavailable")
		return
	}
	in, err := management.DecodeTypedJSONBody[management.SystemErrorSearchQuery](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, management.RequestError(err))
		return
	}
	in.Component = "acme"
	out, err := h.Logs.SearchSystemErrors(r.Context(), in)
	management.RespondStore(w, out, err)
}
func (h Handler) Search(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("pageIndex"))
	size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	exactParam := strings.TrimSpace(r.URL.Query().Get("exact"))
	exact := strings.EqualFold(exactParam, "true") || exactParam == "1"
	out, err := h.Store.SearchACMEOrders(r.Context(), page, size, r.URL.Query().Get("domain"), r.URL.Query().Get("status"), exact)
	management.RespondStore(w, out, err)
}

type orderID struct {
	ID management.ID `json:"id"`
}

func (h Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	in, err := management.DecodeTypedJSONBody[orderID](r.Body, h.BodyMax)
	if err == nil {
		err = h.Store.CancelACMEOrder(r.Context(), in.ID)
	}
	management.RespondStore(w, true, err)
}
func (h Handler) Retry(w http.ResponseWriter, r *http.Request) {
	in, err := management.DecodeTypedJSONBody[orderID](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, management.RequestError(err))
		return
	}
	domain, err := h.Store.RetryACMEOrderForOperator(r.Context(), in.ID)
	if err == nil && h.ACME != nil && domain != "" {
		// Run issuance asynchronously with a detached context so client disconnects
		// or HTTP timeouts do not cancel an in-flight ACME challenge.
		go func(domainName string, id management.ID) {
			ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
			defer cancel()
			if res, triggerErr := h.ACME.RequestNow(ctx, domainName, false); (triggerErr != nil || res.Status == "disabled") && h.Logger != nil {
				h.Logger.Error("trigger ACME order retry", "domain", domainName, "orderId", id, "status", res.Status, "error", triggerErr)
			}
		}(domain, in.ID)
	}
	management.RespondStore(w, true, err)
}
