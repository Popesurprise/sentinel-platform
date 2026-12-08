package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func setup(t *testing.T) *httptest.Server {
	t.Helper()
	var ready atomic.Bool
	ready.Store(true)
	ts := httptest.NewServer(newServer(&ready))
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, method, url, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestCreateAndListOrders(t *testing.T) {
	ts := setup(t)
	resp, body := do(t, http.MethodPost, ts.URL+"/orders", `{"item":"garri","quantity":3}`)
	if resp.StatusCode != http.StatusCreated || !strings.Contains(body, `"id":"ord-000001"`) {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	resp, body = do(t, http.MethodGet, ts.URL+"/orders", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "garri") {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
}

func TestValidation(t *testing.T) {
	ts := setup(t)
	resp, _ := do(t, http.MethodPost, ts.URL+"/orders", `{"item":"","quantity":0}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestFaultInjectionAndMetrics(t *testing.T) {
	ts := setup(t)
	resp, _ := do(t, http.MethodPut, ts.URL+"/admin/faults", `{"error_rate":1}`)
	if resp.StatusCode != 200 {
		t.Fatalf("set faults: %d", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, ts.URL+"/orders", "")
	if resp.StatusCode != 500 {
		t.Fatalf("want injected 500, got %d", resp.StatusCode)
	}
	_, body := do(t, http.MethodGet, ts.URL+"/metrics", "")
	for _, want := range []string{
		`http_requests_total{route="/orders",method="GET",code="500"} 1`,
		`http_request_duration_seconds_count{route="/orders"} 1`,
		`app_build_info{version="dev"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q\n%s", want, body)
		}
	}
}

func TestBadFaultRejected(t *testing.T) {
	ts := setup(t)
	resp, _ := do(t, http.MethodPut, ts.URL+"/admin/faults", `{"error_rate":2}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestReadiness(t *testing.T) {
	var ready atomic.Bool
	ts := httptest.NewServer(newServer(&ready))
	defer ts.Close()
	if r, _ := http.Get(ts.URL + "/readyz"); r.StatusCode != 503 {
		t.Fatalf("want 503 before ready, got %d", r.StatusCode)
	}
	ready.Store(true)
	if r, _ := http.Get(ts.URL + "/readyz"); r.StatusCode != 200 {
		t.Fatalf("want 200 when ready, got %d", r.StatusCode)
	}
}

func TestStoreIsBounded(t *testing.T) {
	s := &store{orders: map[string]Order{}}
	h := s.handle(newFaults())
	for i := 0; i < maxOrders+50; i++ {
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"x","quantity":1}`))
		h(httptest.NewRecorder(), req)
	}
	if got := len(s.orders); got != maxOrders {
		t.Fatalf("want %d orders retained, got %d", maxOrders, got)
	}
	if _, ok := s.orders[orderID(1)]; ok {
		t.Fatal("oldest order should have been evicted")
	}
}
