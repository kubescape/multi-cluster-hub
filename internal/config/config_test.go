package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	defaults := Config{
		ListenAddress: ":8080", DatabasePath: "/data/hub.db", LogLevel: "info", LoggerName: "zap",
		ObjectStore: ObjectStore{Region: "us-east-1", Bucket: "hub"}, ReconcileInterval: Duration(time.Hour),
		Catalogue: Catalogue{Load: true},
	}
	withoutTimer := defaults
	withoutTimer.ReconcileInterval = 0
	airGapped := defaults
	airGapped.Catalogue = Catalogue{}
	mirrored := defaults
	mirrored.Catalogue.URL = "http://mirror.internal/regolibrary/v2.0.39"
	const bucket = `"objectStore": {"bucket": "hub"}`
	tests := []struct {
		name    string
		content string
		want    Config
		wantErr bool
	}{
		{name: "defaults", content: `{` + bucket + `}`, want: defaults},
		{
			name: "overrides",
			content: `{"listenAddress": "127.0.0.1:9000", "externalAddress": "hub.example.com", "databasePath": "hub.db", "logLevel": "debug", "loggerName": "pretty", "syncDebugLogPath": "sync.log",
				"objectStore": {"endpoint": "http://127.0.0.1:8333", "region": "eu-west-1", "bucket": "objects"}, "reconcileInterval": "90m", "metricsWithoutToken": true}`,
			want: Config{
				ListenAddress: "127.0.0.1:9000", ExternalAddress: "hub.example.com", DatabasePath: "hub.db", LogLevel: "debug", LoggerName: "pretty", SyncDebugLogPath: "sync.log",
				ObjectStore: ObjectStore{Endpoint: "http://127.0.0.1:8333", Region: "eu-west-1", Bucket: "objects"}, ReconcileInterval: Duration(90 * time.Minute),
				MetricsWithoutToken: true, Catalogue: Catalogue{Load: true},
			},
		},
		{name: "catalogue loading off", content: `{"catalogue": {"load": false}, ` + bucket + `}`, want: airGapped},
		{name: "catalogue from a mirror", content: `{"catalogue": {"url": "http://mirror.internal/regolibrary/v2.0.39"}, ` + bucket + `}`, want: mirrored},
		{name: "catalogue URL without a scheme", content: `{"catalogue": {"url": "mirror.internal/files"}, ` + bucket + `}`, wantErr: true},
		{name: "catalogue URL with a query", content: `{"catalogue": {"url": "https://mirror.internal/files?tag=v2"}, ` + bucket + `}`, wantErr: true},
		{name: "no reconciliation timer", content: `{"reconcileInterval": "0", ` + bucket + `}`, want: withoutTimer},
		{name: "negative interval", content: `{"reconcileInterval": "-1h", ` + bucket + `}`, wantErr: true},
		{name: "interval without a unit", content: `{"reconcileInterval": "60", ` + bucket + `}`, wantErr: true},
		{name: "interval as a number", content: `{"reconcileInterval": 60, ` + bucket + `}`, wantErr: true},
		{name: "missing port", content: `{"listenAddress": "localhost", ` + bucket + `}`, wantErr: true},
		{name: "empty database path", content: `{"databasePath": "", ` + bucket + `}`, wantErr: true},
		{name: "external address with a query", content: `{"externalAddress": "https://hub.example.com?x=1", ` + bucket + `}`, wantErr: true},
		{name: "unknown level", content: `{"logLevel": "loud", ` + bucket + `}`, wantErr: true},
		{name: "unknown logger", content: `{"loggerName": "fancy", ` + bucket + `}`, wantErr: true},
		{name: "unknown field", content: `{"listenAdress": ":9000", ` + bucket + `}`, wantErr: true},
		{name: "no bucket", content: `{}`, wantErr: true},
		{name: "empty region", content: `{"objectStore": {"bucket": "hub", "region": ""}}`, wantErr: true},
		{name: "object store endpoint without a scheme", content: `{"objectStore": {"bucket": "hub", "endpoint": "127.0.0.1:8333"}}`, wantErr: true},
		{name: "access key in the plain file", content: `{"objectStore": {"bucket": "hub", "accessKey": "x"}}`, wantErr: true},
		{name: "not JSON", content: `listenAddress: :9000`, wantErr: true},
		{
			name:    "postgres with the default port",
			content: `{"postgres": {"host": "db", "database": "hub", "user": "hub", "sslMode": "verify-full"}, ` + bucket + `}`,
			want:    withPostgres(defaults, Postgres{Host: "db", Port: 5432, Database: "hub", User: "hub", SSLMode: "verify-full"}),
		},
		{
			name:    "postgres on another port",
			content: `{"postgres": {"host": "db", "port": 6432, "database": "hub", "user": "hub"}, ` + bucket + `}`,
			want:    withPostgres(defaults, Postgres{Host: "db", Port: 6432, Database: "hub", User: "hub"}),
		},
		{
			name:    "path style off",
			content: `{"objectStore": {"bucket": "hub", "endpoint": "https://s3.example.com", "pathStyle": false}}`,
			want:    withObjectStore(defaults, ObjectStore{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "hub", PathStyle: new(false)}),
		},
		{name: "path style that is not a boolean", content: `{"objectStore": {"bucket": "hub", "pathStyle": "yes"}}`, wantErr: true},
		{name: "postgres without a host", content: `{"postgres": {"database": "hub", "user": "hub"}, ` + bucket + `}`, wantErr: true},
		{name: "postgres without a database", content: `{"postgres": {"host": "db", "user": "hub"}, ` + bucket + `}`, wantErr: true},
		{name: "postgres without a user", content: `{"postgres": {"host": "db", "database": "hub"}, ` + bucket + `}`, wantErr: true},
		{name: "postgres port out of range", content: `{"postgres": {"host": "db", "port": 70000, "database": "hub", "user": "hub"}, ` + bucket + `}`, wantErr: true},
		{name: "unknown sslMode", content: `{"postgres": {"host": "db", "database": "hub", "user": "hub", "sslMode": "on"}, ` + bucket + `}`, wantErr: true},
		{name: "postgres password in the plain file", content: `{"postgres": {"host": "db", "database": "hub", "user": "hub", "password": "x"}, ` + bucket + `}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(cfg, tt.want) {
				t.Errorf("Load() = %+v, want %+v", cfg, tt.want)
			}
		})
	}
}

func withObjectStore(cfg Config, store ObjectStore) Config {
	cfg.ObjectStore = store
	return cfg
}

func withPostgres(cfg Config, postgres Postgres) Config {
	cfg.Postgres = postgres
	return cfg
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "config.json")); err == nil {
		t.Fatal("Load() error = nil, want an error for a missing file")
	}
}

func TestLoadSecrets(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    Secrets
		wantErr bool
	}{
		{name: "no secrets", content: `{}`},
		{
			name:    "object store keys",
			content: `{"objectStore": {"accessKey": "id", "secretKey": "s3cr3t"}}`,
			want:    Secrets{ObjectStore: ObjectStoreSecrets{AccessKey: "id", SecretKey: "s3cr3t"}},
		},
		{name: "access key alone", content: `{"objectStore": {"accessKey": "id"}}`, wantErr: true},
		{name: "secret key alone", content: `{"objectStore": {"secretKey": "s3cr3t"}}`, wantErr: true},
		{name: "unknown field", content: `{"objectStore": {"bucket": "hub"}}`, wantErr: true},
		{name: "secret that is not a string", content: `{"objectStore": {"accessKey": "id", "secretKey": 53173}}`, wantErr: true},
		{
			name:    "postgres password",
			content: `{"postgres": {"password": "s3cr3t"}}`,
			want:    Secrets{Postgres: PostgresSecrets{Password: "s3cr3t"}},
		},
		{name: "postgres password that is not a string", content: `{"postgres": {"password": 53173}}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			secrets, err := LoadSecrets(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadSecrets() error = %v, wantErr %v", err, tt.wantErr)
			}
			if secrets != tt.want {
				t.Errorf("LoadSecrets() = %+v, want %+v", secrets, tt.want)
			}
			if err != nil && (strings.Contains(err.Error(), "53173") || strings.Contains(err.Error(), "s3cr3t")) {
				t.Errorf("LoadSecrets() error shows a secret: %v", err)
			}
		})
	}
	if _, err := LoadSecrets(filepath.Join(t.TempDir(), "config.json")); err == nil {
		t.Error("LoadSecrets() error = nil, want an error for a missing file")
	}
}

func TestParseExternalAddress(t *testing.T) {
	tests := []struct {
		value   string
		want    string
		wantErr bool
	}{
		{value: "hub.example.com", want: "https://hub.example.com"},
		{value: "hub.example.com:8443", want: "https://hub.example.com:8443"},
		{value: "https://hub.example.com/", want: "https://hub.example.com"},
		{value: "http://172.31.75.164:8765", want: "http://172.31.75.164:8765"},
		{value: "https://[::1]:8443", want: "https://[::1]:8443"},
		{value: "https://x.y.z/ks-multi-hub/", want: "https://x.y.z/ks-multi-hub"},
		{value: "x.y.z/tools/hub_1", want: "https://x.y.z/tools/hub_1"},
		{value: "", wantErr: true},
		{value: "https://x.y.z/a b", wantErr: true},
		{value: "https://x.y.z/a/../b", wantErr: true},
		{value: "https://x.y.z/a;id", wantErr: true},
		{value: "https://x.y.z/$(id)", wantErr: true},
		{value: "https://x.y.z/a%2Fb", wantErr: true},
		{value: "https://x.y.z//a", wantErr: true},
		{value: "https://hub.example.com$(id)", wantErr: true},
		{value: "https://hub.example.com;id", wantErr: true},
		{value: "https://hub.example.com'x", wantErr: true},
		{value: "https://hub_example.com", wantErr: true},
		{value: "ftp://hub.example.com", wantErr: true},
		{value: "https://:8443", wantErr: true},
		{value: "https://hub.example.com?x=1", wantErr: true},
		{value: "https://user@hub.example.com", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, err := ParseExternalAddress(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseExternalAddress() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got.String() != tt.want {
				t.Errorf("ParseExternalAddress() = %q, want %q", got, tt.want)
			}
		})
	}
}
