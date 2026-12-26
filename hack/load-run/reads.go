package main

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"
)

type read struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func mainReads(cluster, workload string) []read {
	return []read{
		{"vulnerability totals", "/api/v1/vulnerabilities"},
		{"vulnerability totals, one cluster", "/api/v1/vulnerabilities?cluster=" + cluster},
		{"workload list", "/api/v1/vulnerabilities/workloads"},
		{"workload list, one cluster", "/api/v1/vulnerabilities/workloads?cluster=" + cluster},
		{"workload list, critical", "/api/v1/vulnerabilities/workloads?severity=critical"},
		{"filters", "/api/v1/filters"},
		{"filters, one cluster", "/api/v1/filters?cluster=" + cluster},
		{"compliance", "/api/v1/compliance"},
		{"one workload", "/api/v1/workloads/" + workload},
		{"metrics", "/metrics"},
		{"clusters", "/api/v1/clusters"},
	}
}

type latency struct {
	Read    string  `json:"read"`
	Count   int     `json:"count"`
	Errors  int     `json:"errors"`
	P50Ms   float64 `json:"p50Ms"`
	P95Ms   float64 `json:"p95Ms"`
	MaxMs   float64 `json:"maxMs"`
	Bytes   int     `json:"bytes"`
	samples []time.Duration
}

// reader sends one read at a time, as one user of the pages does.
type reader struct {
	env   *env
	reads []read
	mu    sync.Mutex
	phase map[string]*latency
}

func (r *reader) start() map[string]*latency {
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.phase
	r.phase = map[string]*latency{}
	return previous
}

func (r *reader) run(ctx context.Context) {
	for ctx.Err() == nil {
		for _, read := range r.reads {
			began := time.Now()
			status, body, err := r.env.call(ctx, http.MethodGet, read.Path, "")
			took := time.Since(began)
			if ctx.Err() != nil {
				return
			}
			r.mu.Lock()
			l := r.phase[read.Name]
			if l == nil {
				l = &latency{Read: read.Name}
				r.phase[read.Name] = l
			}
			l.Count++
			if err != nil || status != http.StatusOK {
				l.Errors++
			} else {
				l.samples = append(l.samples, took)
				l.Bytes = len(body)
			}
			r.mu.Unlock()
		}
	}
}

func (r *reader) rounds(ctx context.Context, n int) {
	for ctx.Err() == nil {
		r.mu.Lock()
		done := len(r.phase) == len(r.reads)
		for _, l := range r.phase {
			done = done && l.Count >= n
		}
		r.mu.Unlock()
		if done {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (r *reader) summary(phase map[string]*latency) []latency {
	var result []latency
	for _, read := range r.reads {
		l, ok := phase[read.Name]
		if !ok {
			continue
		}
		samples := slices.Sorted(slices.Values(l.samples))
		if n := len(samples); n > 0 {
			ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
			l.P50Ms, l.P95Ms, l.MaxMs = ms(samples[(n-1)/2]), ms(samples[(n*95+99)/100-1]), ms(samples[n-1])
		}
		result = append(result, *l)
	}
	return result
}
