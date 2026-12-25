package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"example.com/shop/money"
	"example.com/shop/order"
	"example.com/shop/store"
)

type Handler struct {
	service *order.Service
	orders  store.OrderStore
}

func New(service *order.Service, orders store.OrderStore) *Handler {
	return &Handler{service: service, orders: orders}
}

type orderResponse struct {
	ID    string       `json:"id"`
	Total money.Amount `json:"total"`
}

// ServeHTTP answers GET /orders/{id}, and places an order for POST /orders/{id}?cents=100&discount=half.
// It is only called through http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/orders/")
	if r.Method == http.MethodPost {
		cents, err := strconv.Atoi(r.FormValue("cents"))
		if err == nil {
			err = h.service.Place(id, money.New(cents), r.FormValue("discount"))
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	found, ok := h.orders.Find(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(orderResponse{ID: found.ID, Total: found.Total})
}
