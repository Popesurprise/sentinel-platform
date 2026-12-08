// orders-api: the workload that the Sentinel platform deploys, observes and breaks on purpose.
// Stdlib only. Exposes Prometheus text-format metrics, health probes, graceful shutdown,
// and fault injection (latency/error rate) so SLO burn-rate alerts and rollbacks can be exercised.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var version = "dev" // set with -ldflags "-X main.version=..."

// ---------- metrics (minimal Prometheus exposition) ----------

var latencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

type histogram struct {
	counts []uint64
	sum    float64
	count  uint64
}

type metrics struct {
	mu       sync.Mutex
	requests map[string]uint64     // key: route|method|code
	latency  map[string]*histogram // key: route
	inflight atomic.Int64
}

func newMetrics() *metrics {
	return &metrics{requests: map[string]uint64{}, latency: map[string]*histogram{}}
}

func (m *metrics) observe(route, method string, code int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[fmt.Sprintf("%s|%s|%d", route, method, code)]++
	h, ok := m.latency[route]
	if !ok {
		h = &histogram{counts: make([]uint64, len(latencyBuckets))}
		m.latency[route] = h
	}
	s := d.Seconds()
	for i, b := range latencyBuckets {
		if s <= b {
			h.counts[i]++
		}
	}
	h.sum += s
	h.count++
}

func (m *metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	var b strings.Builder

	b.WriteString("# HELP http_requests_total Total HTTP requests.\n# TYPE http_requests_total counter\n")
	keys := make([]string, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := strings.SplitN(k, "|", 3)
		fmt.Fprintf(&b, "http_requests_total{route=%q,method=%q,code=%q} %d\n", p[0], p[1], p[2], m.requests[k])
	}

	b.WriteString("# HELP http_request_duration_seconds Request latency.\n# TYPE http_request_duration_seconds histogram\n")
	routes := make([]string, 0, len(m.latency))
	for r := range m.latency {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, r := range routes {
		h := m.latency[r]
		for i, le := range latencyBuckets {
			fmt.Fprintf(&b, "http_request_duration_seconds_bucket{route=%q,le=\"%g\"} %d\n", r, le, h.counts[i])
		}
		fmt.Fprintf(&b, "http_request_duration_seconds_bucket{route=%q,le=\"+Inf\"} %d\n", r, h.count)
		fmt.Fprintf(&b, "http_request_duration_seconds_sum{route=%q} %g\n", r, h.sum)
		fmt.Fprintf(&b, "http_request_duration_seconds_count{route=%q} %d\n", r, h.count)
	}

	b.WriteString("# HELP http_inflight_requests In-flight requests.\n# TYPE http_inflight_requests gauge\n")
	fmt.Fprintf(&b, "http_inflight_requests %d\n", m.inflight.Load())
	fmt.Fprintf(&b, "# TYPE app_build_info gauge\napp_build_info{version=%q} 1\n", version)
	_, _ = w.Write([]byte(b.String()))
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

func (m *metrics) instrument(route string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.inflight.Add(1)
		defer m.inflight.Add(-1)
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)
		m.observe(route, r.Method, rec.code, time.Since(start))
	})
}

// ---------- fault injection ----------

type faults struct {
	errorRate atomic.Value // float64 0..1
	latency   atomic.Int64 // extra ms
}

func newFaults() *faults {
	f := &faults{}
	f.errorRate.Store(envFloat("FAULT_ERROR_RATE", 0))
	f.latency.Store(int64(envFloat("FAULT_LATENCY_MS", 0)))
	return f
}

func (f *faults) inject(w http.ResponseWriter) bool {
	if ms := f.latency.Load(); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if rand.Float64() < f.errorRate.Load().(float64) {
		http.Error(w, `{"error":"injected fault"}`, http.StatusInternalServerError)
		return true
	}
	return false
}

// PUT /admin/faults {"error_rate":0.2,"latency_ms":300}
func (f *faults) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var in struct {
			ErrorRate *float64 `json:"error_rate"`
			LatencyMS *int64   `json:"latency_ms"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if in.ErrorRate != nil {
			if *in.ErrorRate < 0 || *in.ErrorRate > 1 {
				http.Error(w, "error_rate must be 0..1", http.StatusBadRequest)
				return
			}
			f.errorRate.Store(*in.ErrorRate)
		}
		if in.LatencyMS != nil {
			f.latency.Store(*in.LatencyMS)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"error_rate": f.errorRate.Load(), "latency_ms": f.latency.Load()})
}

// ---------- domain ----------

type Order struct {
	ID       string    `json:"id"`
	Item     string    `json:"item"`
	Quantity int       `json:"quantity"`
	Created  time.Time `json:"created"`
}

// maxOrders bounds memory: the store is a fixed-size window of the newest orders.
// Without it, continuous load grows the map until the pod is OOM-killed.
const maxOrders = 1000

type store struct {
	mu     sync.RWMutex
	orders map[string]Order
	seq    atomic.Uint64
}

func orderID(n uint64) string { return fmt.Sprintf("ord-%06d", n) }

func (s *store) handle(f *faults) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if f.inject(w) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.mu.RLock()
			out := make([]Order, 0, len(s.orders))
			for _, o := range s.orders {
				out = append(out, o)
			}
			s.mu.RUnlock()
			sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
			writeJSON(w, http.StatusOK, out)
		case http.MethodPost:
			var o Order
			if err := json.NewDecoder(r.Body).Decode(&o); err != nil || o.Item == "" || o.Quantity <= 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "item and positive quantity required"})
				return
			}
			n := s.seq.Add(1)
			o.ID = orderID(n)
			o.Created = time.Now().UTC()
			s.mu.Lock()
			s.orders[o.ID] = o
			if n > maxOrders {
				delete(s.orders, orderID(n-maxOrders))
			}
			s.mu.Unlock()
			writeJSON(w, http.StatusCreated, o)
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

// ---------- wiring ----------

func newServer(ready *atomic.Bool) http.Handler {
	m := newMetrics()
	f := newFaults()
	s := &store{orders: map[string]Order{}}

	mux := http.NewServeMux()
	mux.Handle("/orders", m.instrument("/orders", s.handle(f)))
	mux.Handle("/metrics", m)
	mux.Handle("/admin/faults", f)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"version": version})
	})
	return mux
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	addr := ":" + envStr("PORT", "8080")
	var ready atomic.Bool
	srv := &http.Server{Addr: addr, Handler: newServer(&ready), ReadHeaderTimeout: 5 * time.Second}

	go func() {
		log.Info("starting", "addr", addr, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()
	ready.Store(true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	<-ctx.Done()

	// Fail readiness first so the endpoint is removed from Service before we stop accepting.
	ready.Store(false)
	time.Sleep(time.Duration(envFloat("SHUTDOWN_DRAIN_SECONDS", 5)) * time.Second)
	shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Error("shutdown", "err", err)
	}
	log.Info("stopped")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func envStr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envFloat(k string, d float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return v
	}
	return d
}
