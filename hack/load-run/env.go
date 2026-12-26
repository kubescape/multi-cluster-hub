package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/postgres"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlite"
)

const (
	storeSettings    = "internal/s3store/s3storetest/store.json"
	postgresSettings = "internal/sqlstore/sqlstoretest/postgres.json"
	hubToken         = "load-run-token-0123456789"
)

type storeConfig struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
}

// The prefixes let a later run remove only what load runs left.
const (
	dirPrefix      = "hub-load-run-"
	bucketPrefix   = "hub-load-run-"
	databasePrefix = "hub_load_run_"
)

// record is written before each creation, so that a run that dies leaves its names.
type record struct {
	Bucket   string `json:"bucket,omitempty"`
	Database string `json:"database,omitempty"`
}

type env struct {
	dir      string
	lock     *os.File // the kernel releases it when the run dies
	record   record
	store    storeConfig
	s3       *s3.Client
	bucket   string
	database string
	pg       postgres.Options
	hub      *exec.Cmd
	hubURL   string
	hubLog   string
	cleanups []func() error
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

func (e *env) writeRecord() error {
	data, _ := json.Marshal(e.record)
	return os.WriteFile(filepath.Join(e.dir, "run.json"), data, 0o600)
}

func lockDir(dir string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func newEnv(ctx context.Context, workDir, database string, sweepOnly bool) (*env, error) {
	e := &env{}
	if err := readJSON(storeSettings, &e.store); err != nil {
		return e, fmt.Errorf("run the load run from the root of the repository: %w", err)
	}
	if err := readJSON(postgresSettings, &e.pg); err != nil {
		return e, err
	}
	e.s3 = s3.New(s3.Options{
		BaseEndpoint: &e.store.Endpoint, Region: e.store.Region, UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: e.store.AccessKey, SecretAccessKey: e.store.SecretKey}, nil
		}),
	})
	if err := e.sweep(ctx, workDir); err != nil || sweepOnly {
		return e, err
	}
	dir, err := os.MkdirTemp(workDir, dirPrefix)
	if err != nil {
		return e, err
	}
	e.dir = dir
	e.cleanups = append(e.cleanups, func() error { return os.RemoveAll(dir) })
	if e.lock, err = lockDir(dir); err != nil {
		return e, err
	}

	e.bucket = bucketPrefix + uuid.NewString()
	e.record.Bucket = e.bucket
	if err := e.writeRecord(); err != nil {
		return e, err
	}
	if _, err := e.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &e.bucket}); err != nil {
		return e, fmt.Errorf("create bucket at %s: %w", e.store.Endpoint, err)
	}
	e.cleanups = append(e.cleanups, func() error { return e.removeBucket(e.bucket) })

	if database == "postgres" {
		e.database = databasePrefix + strings.ReplaceAll(uuid.NewString(), "-", "")
		e.record.Database = e.database
		if err := e.writeRecord(); err != nil {
			return e, err
		}
		server, err := postgres.Open(ctx, e.pg)
		if err != nil {
			return e, err
		}
		defer server.Close()
		if _, err := server.ExecContext(ctx, `CREATE DATABASE `+e.database); err != nil {
			return e, err
		}
		e.cleanups = append(e.cleanups, func() error { return e.dropDatabase(e.database) })
		e.pg.Database = e.database
	}
	return e, nil
}

func (e *env) sweep(ctx context.Context, workDir string) error {
	dirs, err := filepath.Glob(filepath.Join(workDir, dirPrefix+"*"))
	if err != nil {
		return err
	}
	var errs []error
	for _, dir := range dirs {
		lock, err := lockDir(dir)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			continue // a live run
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var left record
		if err := readJSON(filepath.Join(dir, "run.json"), &left); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		} else {
			fmt.Printf("removing what a dead run left: %s %+v\n", dir, left)
			if strings.HasPrefix(left.Database, databasePrefix) {
				errs = append(errs, e.dropDatabase(left.Database))
			}
			if strings.HasPrefix(left.Bucket, bucketPrefix) {
				errs = append(errs, e.removeBucket(left.Bucket))
			}
			errs = append(errs, os.RemoveAll(dir))
		}
		lock.Close()
	}
	return errors.Join(errs...)
}

func (e *env) close() error {
	var errs []error
	if e.hub != nil && e.hub.Process != nil {
		_ = e.hub.Process.Signal(syscall.SIGTERM)
		_ = e.hub.Wait()
	}
	for i := len(e.cleanups) - 1; i >= 0; i-- {
		errs = append(errs, e.cleanups[i]())
	}
	if e.lock != nil {
		e.lock.Close()
	}
	return errors.Join(errs...)
}

func (e *env) dropDatabase(name string) error {
	server, err := postgres.Open(context.Background(), e.pg)
	if err != nil {
		return err
	}
	defer server.Close()
	_, err = server.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	return err
}

func (e *env) removeBucket(bucket string) error {
	ctx := context.Background()
	var missing *types.NotFound
	if _, err := e.s3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &bucket}); errors.As(err, &missing) {
		return nil
	}
	pages := s3.NewListObjectsV2Paginator(e.s3, &s3.ListObjectsV2Input{Bucket: &bucket})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		if len(page.Contents) == 0 {
			continue
		}
		objects := make([]types.ObjectIdentifier, len(page.Contents))
		for i, object := range page.Contents {
			objects[i] = types.ObjectIdentifier{Key: object.Key}
		}
		if _, err := e.s3.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &bucket, Delete: &types.Delete{Objects: objects}}); err != nil {
			return err
		}
	}
	_, err := e.s3.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &bucket})
	return err
}

func (e *env) startHub(ctx context.Context, goTool string) error {
	binary := filepath.Join(e.dir, "multi-cluster-hub")
	if out, err := exec.CommandContext(ctx, goTool, "build", "-o", binary, "./cmd/multi-cluster-hub").CombinedOutput(); err != nil {
		return fmt.Errorf("build the hub: %w\n%s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	address := listener.Addr().String()
	listener.Close()
	e.hubURL = "http://" + address

	settings := map[string]any{
		"listenAddress": address, "externalAddress": e.hubURL, "reconcileInterval": "1h", "logLevel": "warning", "loggerName": "zap",
		"objectStore": map[string]string{"endpoint": e.store.Endpoint, "region": e.store.Region, "bucket": e.bucket},
	}
	secrets := map[string]any{"objectStore": map[string]string{"accessKey": e.store.AccessKey, "secretKey": e.store.SecretKey}}
	if e.database != "" {
		settings["postgres"] = map[string]any{"host": e.pg.Host, "port": e.pg.Port, "database": e.pg.Database, "user": e.pg.User, "sslMode": e.pg.SSLMode}
		secrets["postgres"] = map[string]string{"password": e.pg.Password}
	} else {
		settings["databasePath"] = filepath.Join(e.dir, "hub.db")
	}
	configPath, secretPath := filepath.Join(e.dir, "config.json"), filepath.Join(e.dir, "secret-config.json")
	for path, content := range map[string]any{configPath: settings, secretPath: secrets} {
		data, _ := json.Marshal(content)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	e.hubLog = filepath.Join(e.dir, "hub.log")
	output, err := os.Create(e.hubLog)
	if err != nil {
		return err
	}
	e.hub = exec.Command(binary, "-config", configPath, "-secret-config", secretPath)
	e.hub.Stdout, e.hub.Stderr = output, output
	// The hub must not outlive a run that is killed before it can clean up.
	e.hub.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := e.hub.Start(); err != nil {
		return err
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if response, err := http.Get(e.hubURL + "/healthz"); err == nil {
			response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			return errors.New("the hub does not answer; see " + e.hubLog)
		}
	}
	status, _, err := e.call(ctx, http.MethodPut, "/api/v1/token", `{"token": "`+hubToken+`"}`)
	if err == nil && status != http.StatusNoContent {
		err = fmt.Errorf("set the hub token: status %d", status)
	}
	return err
}

func (e *env) call(ctx context.Context, method, path, body string) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, e.hubURL+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Authorization", "Bearer "+hubToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	var buffer bytes.Buffer
	_, err = buffer.ReadFrom(response.Body)
	return response.StatusCode, buffer.Bytes(), err
}

func (e *env) addCluster(ctx context.Context, name string) (string, string, error) {
	status, body, err := e.call(ctx, http.MethodPost, "/api/v1/clusters", `{"name": "`+name+`"}`)
	if err != nil {
		return "", "", err
	}
	if status != http.StatusCreated {
		return "", "", fmt.Errorf("add cluster %s: status %d: %s", name, status, body)
	}
	var added struct {
		Credentials struct{ Account, AccessKey string }
	}
	err = json.Unmarshal(body, &added)
	return added.Credentials.Account, added.Credentials.AccessKey, err
}

func (e *env) storedObjects(ctx context.Context) (int, error) {
	status, body, err := e.call(ctx, http.MethodGet, "/api/v1/clusters", "")
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		return 0, fmt.Errorf("list clusters: status %d", status)
	}
	var list struct {
		Items []struct{ ObjectCount int }
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return 0, err
	}
	total := 0
	for _, item := range list.Items {
		total += item.ObjectCount
	}
	return total, nil
}

func (e *env) hubProblems() map[string]int {
	problems := map[string]int{}
	data, _ := os.ReadFile(e.hubLog)
	for _, line := range bytes.Split(data, []byte("\n")) {
		var entry struct{ Level, Msg, Error string }
		if json.Unmarshal(line, &entry) == nil && entry.Level != "" && entry.Level != "info" && entry.Level != "debug" {
			problems[entry.Level+": "+entry.Msg+": "+entry.Error[:min(len(entry.Error), 100)]]++
		}
	}
	return problems
}

func (e *env) hubMemory() int64 {
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", e.hub.Process.Pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(status), "\n") {
		if value, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
			return kb << 10
		}
	}
	return 0
}

func (e *env) hubCPU() time.Duration {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", e.hub.Process.Pid))
	if err != nil {
		return 0
	}
	// The command name may hold spaces; utime and stime are fields 12 and 13 after it.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 13 {
		return 0
	}
	user, _ := strconv.ParseInt(fields[11], 10, 64)
	system, _ := strconv.ParseInt(fields[12], 10, 64)
	// Linux counts in clock ticks of 1/100 s.
	return time.Duration(user+system) * 10 * time.Millisecond
}

type tableSize struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

func (e *env) indexSize(ctx context.Context) ([]tableSize, int64, error) {
	var db *sqlstore.DB
	var err error
	if e.database != "" {
		db, err = postgres.Open(ctx, e.pg)
	} else {
		db, err = sqlite.Open(filepath.Join(e.dir, "hub.db"))
	}
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()
	var sizes []tableSize
	for _, table := range append([]string{"objects"}, sqlstore.RowTables...) {
		size := tableSize{Table: table}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&size.Rows); err != nil {
			return nil, 0, err
		}
		query := `SELECT pg_total_relation_size($1)`
		if e.database == "" {
			query = `SELECT COALESCE(SUM(pgsize), 0) FROM dbstat WHERE name IN (SELECT name FROM sqlite_master WHERE tbl_name = $1)`
		}
		if err := db.QueryRowContext(ctx, query, table).Scan(&size.Bytes); err != nil {
			return nil, 0, err
		}
		sizes = append(sizes, size)
	}
	var total int64
	if e.database != "" {
		err = db.QueryRowContext(ctx, `SELECT pg_database_size(current_database())`).Scan(&total)
	} else {
		// Pages that wait in the WAL file for a checkpoint count apart.
		err = db.QueryRowContext(ctx, `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&total)
		if info, statErr := os.Stat(filepath.Join(e.dir, "hub.db-wal")); statErr == nil {
			sizes = append(sizes, tableSize{Table: "(WAL file)", Bytes: info.Size()})
		}
	}
	return sizes, total, err
}

func (e *env) bucketSize(ctx context.Context) (int64, int64, error) {
	var count, size int64
	pages := s3.NewListObjectsV2Paginator(e.s3, &s3.ListObjectsV2Input{Bucket: &e.bucket})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return 0, 0, err
		}
		for _, object := range page.Contents {
			count++
			size += aws.ToInt64(object.Size)
		}
	}
	return count, size, nil
}
