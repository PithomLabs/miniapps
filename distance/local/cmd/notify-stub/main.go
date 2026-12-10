// Command notify-stub serves the POC's deterministic fake
// notification provider (local dev tooling — the demo host's ack
// Job calls it over loopback HTTP; nothing real is ever notified).
//
//	notify-stub --port PORT
//
// Contract (see distance/core/demo/caps.go for the consumer side):
//
//	POST /send {"request_id","effect"} → {"sent":true} (recorded
//	  once per effect id — duplicates converge).
//	GET /status?effect=X → {"sent":true|false}.
//	GET /received → [{"request_id","effect"}...] in arrival order
//	  (drill/demo introspection only).
//
// Records live in memory (a restart forgets — the drill/demo
// tolerates it: fx markers, not the stub, own dedup truth).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

type receipt struct {
	RequestID string `json:"request_id"`
	Effect    string `json:"effect"`
}

type stub struct {
	mu   sync.Mutex
	seen map[string]receipt
	rec  []receipt
}

func (s *stub) send(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in receipt
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&in); err != nil || in.Effect == "" {
		http.Error(w, "effect required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if _, ok := s.seen[in.Effect]; !ok {
		s.seen[in.Effect] = in
		s.rec = append(s.rec, in)
		fmt.Printf("notify-stub: receipt effect=%s request=%s\n", in.Effect, in.RequestID)
	} else {
		fmt.Printf("notify-stub: duplicate effect=%s (deduped)\n", in.Effect)
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"sent":true}`))
}

func (s *stub) status(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	_, ok := s.seen[r.URL.Query().Get("effect")]
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if ok {
		_, _ = w.Write([]byte(`{"sent":true}`))
	} else {
		_, _ = w.Write([]byte(`{"sent":false}`))
	}
}

func (s *stub) received(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := append([]receipt(nil), s.rec...)
	s.mu.Unlock()
	if out == nil {
		out = []receipt{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func main() {
	port := flag.Int("port", 0, "loopback port")
	flag.Parse()
	if *port <= 0 || *port > 65535 {
		fmt.Fprintln(os.Stderr, "notify-stub: --port must be 1..65535")
		os.Exit(2)
	}
	s := &stub{seen: map[string]receipt{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/send", s.send)
	mux.HandleFunc("/status", s.status)
	mux.HandleFunc("/received", s.received)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok notify-stub"))
	})
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "notify-stub: listen:", err)
		os.Exit(1)
	}
	fmt.Printf("notify-stub: on %s\n", addr)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "notify-stub:", err)
		os.Exit(1)
	}
}
