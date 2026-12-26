// Command load-run measures a hub under simulated member clusters. README.md says how to run it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type options struct {
	clusters, workloads, manifestKB int
	changesPerMinute                int
	kubescapeShare                  float64
	churn, syncTimeout, settle      time.Duration
	quietRounds                     int
	database, workDir, goTool, out  string
}

type phase struct {
	Name          string    `json:"name"`
	Seconds       float64   `json:"seconds"`
	Messages      int64     `json:"messages"`
	MessageBytes  int64     `json:"messageBytes"`
	Changes       int64     `json:"changes"`
	HubCPUSeconds float64   `json:"hubCpuSeconds"`
	HubPeakRSS    int64     `json:"hubPeakRssBytes"`
	Reads         []latency `json:"reads"`
}

type result struct {
	Options struct {
		Clusters, Workloads, ManifestKB, ChangesPerMinute int
		KubescapeShare                                    float64
		Database                                          string
	} `json:"options"`
	Machine          string         `json:"machine"`
	ObjectsPerMember int            `json:"objectsPerMember"`
	BytesPerMember   int64          `json:"bytesPerMember"`
	SyncSeconds      float64        `json:"syncSeconds"`
	Missing          int            `json:"missingAfterSync"`
	ObjectsPerSecond float64        `json:"objectsPerSecond"`
	MaxBacklog       int64          `json:"maxBacklog"`
	Phases           []phase        `json:"phases"`
	Tables           []tableSize    `json:"tables"`
	IndexBytes       int64          `json:"indexBytes"`
	Blobs            int64          `json:"blobs"`
	BlobBytes        int64          `json:"blobBytes"`
	HubProblems      map[string]int `json:"hubProblems"`
}

func main() {
	var o options
	flag.IntVar(&o.clusters, "clusters", 50, "member clusters that connect")
	flag.IntVar(&o.workloads, "workloads", 100, "workloads of each member")
	flag.IntVar(&o.manifestKB, "manifest-kb", 40, "size of a vulnerability manifest")
	flag.IntVar(&o.changesPerMinute, "changes-per-minute", 30, "object changes of each member per minute after the first sync")
	flag.Float64Var(&o.kubescapeShare, "kubescape-share", 0.2, "share of the changes that are new scan results")
	flag.DurationVar(&o.churn, "churn", 2*time.Minute, "how long the members keep changing objects")
	flag.DurationVar(&o.syncTimeout, "sync-timeout", time.Hour, "how long the first sync may take")
	flag.DurationVar(&o.settle, "settle", 2*time.Minute, "how long the first sync may store nothing before it counts as done")
	flag.IntVar(&o.quietRounds, "quiet-rounds", 3, "rounds of reads after the changes stop")
	flag.StringVar(&o.database, "database", "sqlite", "sqlite or postgres")
	cache, _ := os.UserCacheDir()
	flag.StringVar(&o.workDir, "work-dir", cache, "where the run keeps the hub binary, its SQLite file and its log")
	flag.StringVar(&o.goTool, "go", "go", "the go command that builds the hub")
	flag.StringVar(&o.out, "out", "", "file that receives the results as JSON")
	clean := flag.Bool("clean", false, "only remove what dead runs in -work-dir left")
	flag.Parse()

	// SIGHUP too: a closed terminal must not skip the clean-up.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	e, err := newEnv(ctx, o.workDir, o.database, *clean)
	if err == nil && !*clean {
		err = run(ctx, e, o)
	}
	if closeErr := e.close(); closeErr != nil {
		fmt.Fprintln(os.Stderr, "clean up:", closeErr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "load run:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, e *env, o options) error {
	s, err := loadShape(o.workloads, o.manifestKB)
	if err != nil {
		return err
	}
	if err := e.startHub(ctx, o.goTool); err != nil {
		return err
	}
	var r result
	r.Options.Clusters, r.Options.Workloads, r.Options.ManifestKB = o.clusters, o.workloads, o.manifestKB
	r.Options.ChangesPerMinute, r.Options.KubescapeShare, r.Options.Database = o.changesPerMinute, o.kubescapeShare, o.database
	r.Machine = machine()

	t := &traffic{}
	members := make([]*member, o.clusters)
	for i := range members {
		name := fmt.Sprintf("member-%02d", i)
		account, accessKey, err := e.addCluster(ctx, name)
		if err != nil {
			return err
		}
		members[i] = newMember(name, account, accessKey, s, t)
	}
	r.ObjectsPerMember, r.BytesPerMember = members[0].size()
	expected := r.ObjectsPerMember * o.clusters
	fmt.Printf("%d members of %d objects (%.1f MiB each), %d objects in all, on %s\n",
		o.clusters, r.ObjectsPerMember, float64(r.BytesPerMember)/(1<<20), expected, o.database)

	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	rd := &reader{env: e, reads: mainReads(members[0].name, "app-001")}
	rd.start()
	go rd.run(runCtx)
	var peak atomic.Int64
	go func() {
		for runCtx.Err() == nil {
			if rss := e.hubMemory(); rss > peak.Load() {
				peak.Store(rss)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
	measure := func(name string, began time.Time, cpu time.Duration, messages, bytes, changes int64) {
		r.Phases = append(r.Phases, phase{
			Name: name, Seconds: time.Since(began).Seconds(),
			Messages: t.messages.Load() - messages, MessageBytes: t.bytes.Load() - bytes, Changes: t.changes.Load() - changes,
			HubCPUSeconds: (e.hubCPU() - cpu).Seconds(), HubPeakRSS: peak.Swap(0), Reads: rd.summary(rd.start()),
		})
		fmt.Printf("phase %s done after %.0fs\n", name, time.Since(began).Seconds())
	}

	began, cpu := time.Now(), e.hubCPU()
	var wg sync.WaitGroup
	for _, m := range members {
		wg.Go(func() { _ = m.run(runCtx, synchronizerURL(e.hubURL)) })
	}
	// A message the hub fails to store waits for the next pass, so the wait also ends when nothing more arrives.
	stored, grew := 0, time.Now()
	for stored < expected && (stored == 0 || time.Since(grew) < o.settle) {
		if time.Since(began) > o.syncTimeout {
			return fmt.Errorf("the hub holds %d of %d objects after %s; see %s", stored, expected, o.syncTimeout, e.hubLog)
		}
		time.Sleep(2 * time.Second)
		now, err := e.storedObjects(ctx)
		if err != nil {
			return err
		}
		if now > stored {
			stored, grew = now, time.Now()
		}
		fmt.Printf("  %.0fs: %d of %d objects stored\n", time.Since(began).Seconds(), stored, expected)
	}
	r.SyncSeconds = grew.Sub(began).Seconds()
	r.ObjectsPerSecond = float64(stored) / r.SyncSeconds
	r.Missing = expected - stored
	measure("first sync", began, cpu, 0, 0, 0)

	began, cpu = time.Now(), e.hubCPU()
	messages, bytes, changes := t.messages.Load(), t.bytes.Load(), t.changes.Load()
	churnCtx, stopChurn := context.WithTimeout(runCtx, o.churn)
	var churn sync.WaitGroup
	for i, m := range members {
		churn.Go(func() {
			random := rand.New(rand.NewPCG(uint64(i), 7))
			interval := time.Minute / time.Duration(max(1, o.changesPerMinute))
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-churnCtx.Done():
					return
				case <-ticker.C:
					m.change(random, o.kubescapeShare)
				}
			}
		})
	}
	churn.Wait()
	stopChurn()
	measure("changes", began, cpu, messages, bytes, changes)

	began, cpu = time.Now(), e.hubCPU()
	messages, bytes, changes = t.messages.Load(), t.bytes.Load(), t.changes.Load()
	rd.rounds(ctx, o.quietRounds)
	measure("quiet", began, cpu, messages, bytes, changes)
	r.MaxBacklog = t.backlog.Load()

	if r.Tables, r.IndexBytes, err = e.indexSize(ctx); err != nil {
		return err
	}
	if r.Blobs, r.BlobBytes, err = e.bucketSize(ctx); err != nil {
		return err
	}
	stopRun()
	wg.Wait()
	r.HubProblems = e.hubProblems()
	report(r)
	if o.out != "" {
		data, _ := json.MarshalIndent(r, "", "  ")
		return os.WriteFile(o.out, data, 0o644)
	}
	return nil
}

func procField(path, field string) string {
	info, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	for _, line := range strings.Split(string(info), "\n") {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == field {
			return strings.TrimSpace(value)
		}
	}
	return "unknown"
}

func machine() string {
	return fmt.Sprintf("%s, %d CPUs, memory %s, %s/%s, %s", procField("/proc/cpuinfo", "model name"), runtime.NumCPU(),
		procField("/proc/meminfo", "MemTotal"), runtime.GOOS, runtime.GOARCH, runtime.Version())
}

func report(r result) {
	mib := func(n int64) float64 { return float64(n) / (1 << 20) }
	fmt.Printf("\nMachine: %s\n", r.Machine)
	fmt.Printf("Members: %d × %d objects (%.1f MiB), %d workloads each, %s\n",
		r.Options.Clusters, r.ObjectsPerMember, mib(r.BytesPerMember), r.Options.Workloads, r.Options.Database)
	fmt.Printf("First sync: %.0f s, %.0f objects/s, %d objects missing; most messages waiting at one member: %d\n",
		r.SyncSeconds, r.ObjectsPerSecond, r.Missing, r.MaxBacklog)
	for _, p := range r.Phases {
		fmt.Printf("\nPhase %s: %.0f s, %d messages (%.1f MiB), %d changes, hub CPU %.0f s, hub peak RSS %.0f MiB\n",
			p.Name, p.Seconds, p.Messages, mib(p.MessageBytes), p.Changes, p.HubCPUSeconds, mib(p.HubPeakRSS))
		fmt.Printf("| read | n | errors | p50 ms | p95 ms | max ms | KiB |\n|---|---|---|---|---|---|---|\n")
		for _, l := range p.Reads {
			fmt.Printf("| %s | %d | %d | %.0f | %.0f | %.0f | %.0f |\n", l.Read, l.Count, l.Errors, l.P50Ms, l.P95Ms, l.MaxMs, float64(l.Bytes)/1024)
		}
	}
	fmt.Printf("\nIndex: %.1f MiB\n", mib(r.IndexBytes))
	for _, table := range r.Tables {
		fmt.Printf("  %s: %d rows, %.1f MiB\n", table.Table, table.Rows, mib(table.Bytes))
	}
	fmt.Printf("Bucket: %d blobs, %.1f MiB\n", r.Blobs, mib(r.BlobBytes))
	for message, count := range r.HubProblems {
		fmt.Printf("Hub log: %d × %s\n", count, message)
	}
}
