package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"example.com/shop/order"
	"example.com/shop/store"
)

func get(path string) *httptest.ResponseRecorder {
	orders := store.NewMemory()
	var handler http.Handler = New(order.New(orders), orders)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

func TestGetOrder(t *testing.T) {
	want, err := os.ReadFile("testdata/order.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := get("/orders/seed-1").Body.String(); got != string(want) {
		t.Errorf("response = %s, want %s", got, want)
	}
}

func TestNotFound(t *testing.T) {
	if got := get("/orders/unknown").Code; got != http.StatusNotFound {
		t.Errorf("status = %d, want 404", got)
	}
}
