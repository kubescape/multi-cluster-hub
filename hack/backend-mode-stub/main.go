// Stub backend for the backend-mode spike (T0.3): answers service discovery,
// points every service at itself, and logs whatever member-cluster components send.
//
//	go run hack/backend-mode-stub/main.go -host 172.31.75.164 -log /tmp/stub.jsonl
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	host     = flag.String("host", "127.0.0.1", "address member clusters use to reach this stub")
	logPath  = flag.String("log", "stub.jsonl", "request log (JSON lines)")
	onlySync = flag.Bool("only-synchronizer", false, "advertise the synchronizer URL only; leave the other services empty")

	mu  sync.Mutex
	out *os.File
)

// one port per advertised service, so each request is attributed to the URL it came through
const (
	portAPI      = 8765 // .Values.server: service discovery and api-server
	portEvents   = 8766 // event-receiver-http
	portSync     = 8767 // synchronizer (websocket)
	portMetrics  = 8768 // metrics (OTLP gRPC, raw TCP here)
	portStorage  = 8769 // storage (gRPC, raw TCP here)
	bodyHeadSize = 400
)

func record(entry map[string]any) {
	entry["ts"] = time.Now().UTC().Format(time.RFC3339)
	line, _ := json.Marshal(entry)
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintln(out, string(line))
	fmt.Println(string(line))
}

func discovery(version string) map[string]any {
	services := map[string]string{
		"event-receiver-http": fmt.Sprintf("http://%s:%d", *host, portEvents),
		"api-server":          fmt.Sprintf("http://%s:%d", *host, portAPI),
		"metrics":             fmt.Sprintf("%s:%d", *host, portMetrics),
		"synchronizer":        fmt.Sprintf("ws://%s:%d", *host, portSync),
		"storage":             fmt.Sprintf("grpc://%s:%d", *host, portStorage),
	}
	if *onlySync {
		for name := range services {
			if name != "synchronizer" {
				services[name] = ""
			}
		}
	}
	return map[string]any{"version": version, "response": services}
}

func handler(service string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		names := make([]string, 0, len(r.Header))
		for name := range r.Header {
			names = append(names, name)
		}
		sort.Strings(names)
		head := string(body)
		if len(head) > bodyHeadSize {
			head = head[:bodyHeadSize]
		}
		record(map[string]any{
			"service": service, "remote": r.RemoteAddr, "method": r.Method,
			"path": r.URL.Path, "query": r.URL.RawQuery, "userAgent": r.UserAgent(),
			"headers": names, "websocket": strings.EqualFold(r.Header.Get("Upgrade"), "websocket"),
			"contentType": r.Header.Get("Content-Type"), "bodyBytes": len(body), "bodyHead": head,
		})

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/servicediscovery") {
			version := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")[0]
			_ = json.NewEncoder(w).Encode(discovery(version))
			return
		}
		fmt.Fprint(w, "{}")
	})
}

func tcpLogger(service string, port int) {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		log.Fatal(err)
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			continue
		}
		record(map[string]any{"service": service, "remote": conn.RemoteAddr().String(), "tcpConnect": true})
		conn.Close()
	}
}

func main() {
	flag.Parse()
	var err error
	if out, err = os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
		log.Fatal(err)
	}
	go tcpLogger("metrics", portMetrics)
	go tcpLogger("storage", portStorage)
	for service, port := range map[string]int{"event-receiver-http": portEvents, "synchronizer": portSync} {
		go func() { log.Fatal(http.ListenAndServe(fmt.Sprintf(":%d", port), handler(service))) }()
	}
	log.Printf("stub listening on %s, ports %d-%d, logging to %s", *host, portAPI, portStorage, *logPath)
	log.Fatal(http.ListenAndServe(fmt.Sprintf(":%d", portAPI), handler("api-server")))
}
