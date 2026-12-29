// Package config loads the hub configuration from a JSON file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
)

const (
	DefaultPath          = "/etc/config/config.json"
	DefaultSecretPath    = "/etc/secret-config/config.json"
	defaultListenAddress = ":8080"
	defaultDatabasePath  = "/data/hub.db"
	defaultLogLevel      = "info"
	defaultLoggerName    = "zap"
	defaultRegion        = "us-east-1"
	defaultReconcile     = Duration(time.Hour)
)

// Duration is a time span that the config file writes as a string, such as "1h" or "90s".
type Duration time.Duration

func (d *Duration) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return errors.New(`a duration is a string such as "1h"`)
	}
	parsed, err := time.ParseDuration(text)
	if err != nil {
		return err
	}
	*d = Duration(parsed)
	return nil
}

type Config struct {
	ListenAddress string `json:"listenAddress"`
	// ExternalAddress is where member clusters reach the hub. Empty until it is known.
	ExternalAddress string `json:"externalAddress"`
	// DatabasePath is the SQLite file. Its directory must exist. Unused with Postgres.
	DatabasePath string `json:"databasePath"`
	// Postgres, when it has a host, holds the database instead of SQLite.
	Postgres    Postgres    `json:"postgres"`
	ObjectStore ObjectStore `json:"objectStore"`
	// ReconcileInterval is the time between two reconciliations with a connected
	// cluster. Zero leaves only the one at connect.
	ReconcileInterval Duration `json:"reconcileInterval"`
	LogLevel          string   `json:"logLevel"`
	LoggerName        string   `json:"loggerName"`
	// SyncDebugLogPath turns the debug mode on: the hub appends every sync message
	// it receives and sends to this file. Empty means off.
	SyncDebugLogPath string `json:"syncDebugLogPath"`
	// MetricsWithoutToken opens /metrics to callers without the hub token.
	MetricsWithoutToken bool      `json:"metricsWithoutToken"`
	Catalogue           Catalogue `json:"catalogue"`
}

// Catalogue says where the hub loads the regolibrary catalogue from at run time.
type Catalogue struct {
	// Load turns loading on. Off, the hub makes no outbound call and keeps the catalogue bundled with it.
	Load bool `json:"load"`
	// URL holds the release's files. Empty means regolibrary's latest release on GitHub.
	URL string `json:"url"`
}

// ObjectStore is the S3 bucket that holds the objects of the member clusters.
type ObjectStore struct {
	// Endpoint is the URL of an S3-compatible store. Empty means AWS S3.
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
	// Bucket must exist. The hub does not create it.
	Bucket string `json:"bucket"`
	// PathStyle puts the bucket in the path instead of the host name. Absent means
	// path style with an endpoint and the host name on AWS S3.
	PathStyle *bool `json:"pathStyle"`
}

// Postgres is a database on a Postgres server. Its password is in the secret config file.
type Postgres struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	// SSLMode is a libpq sslmode, such as require or verify-full. Empty means prefer.
	SSLMode string `json:"sslMode"`
}

// Secrets is the content of the secret config file.
type Secrets struct {
	ObjectStore ObjectStoreSecrets `json:"objectStore"`
	Postgres    PostgresSecrets    `json:"postgres"`
}

type PostgresSecrets struct {
	Password string `json:"password"`
}

// ObjectStoreSecrets may be empty for a store that takes unsigned requests.
type ObjectStoreSecrets struct {
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
}

// decode reads a JSON file into target and rejects fields that target does not have.
func decode(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func Load(path string) (Config, error) {
	cfg := Config{
		ListenAddress:     defaultListenAddress,
		DatabasePath:      defaultDatabasePath,
		ObjectStore:       ObjectStore{Region: defaultRegion},
		ReconcileInterval: defaultReconcile,
		LogLevel:          defaultLogLevel,
		LoggerName:        defaultLoggerName,
		Catalogue:         Catalogue{Load: true},
	}
	if err := decode(path, &cfg); err != nil {
		return Config{}, err
	}
	if _, _, err := net.SplitHostPort(cfg.ListenAddress); err != nil {
		return Config{}, fmt.Errorf("listenAddress: %w", err)
	}
	if cfg.ExternalAddress != "" {
		if _, err := ParseExternalAddress(cfg.ExternalAddress); err != nil {
			return Config{}, fmt.Errorf("externalAddress: %w", err)
		}
	}
	if cfg.DatabasePath == "" {
		return Config{}, errors.New("databasePath is empty")
	}
	if err := checkPostgres(&cfg.Postgres); err != nil {
		return Config{}, fmt.Errorf("postgres: %w", err)
	}
	if cfg.ObjectStore.Endpoint != "" {
		if u, err := url.Parse(cfg.ObjectStore.Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, fmt.Errorf("objectStore.endpoint: %q is not an http or https URL", cfg.ObjectStore.Endpoint)
		}
	}
	if cfg.ObjectStore.Region == "" {
		return Config{}, errors.New("objectStore.region is empty")
	}
	if cfg.ObjectStore.Bucket == "" {
		return Config{}, errors.New("objectStore.bucket is empty")
	}
	if cfg.Catalogue.URL != "" {
		if u, err := url.Parse(cfg.Catalogue.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.RawQuery != "" || u.Fragment != "" {
			return Config{}, fmt.Errorf("catalogue.url: %q is not an http or https URL without a query", cfg.Catalogue.URL)
		}
	}
	if cfg.ReconcileInterval < 0 {
		return Config{}, errors.New("reconcileInterval is negative")
	}
	if helpers.ToLevel(cfg.LogLevel) == helpers.UnknownLevel {
		return Config{}, fmt.Errorf("logLevel: unknown level %q", cfg.LogLevel)
	}
	if !slices.Contains(logger.ListLoggersNames(), cfg.LoggerName) {
		return Config{}, fmt.Errorf("loggerName: unknown logger %q", cfg.LoggerName)
	}
	return cfg, nil
}

var sslModes = []string{"", "disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

// checkPostgres checks the settings of a Postgres database and fills in the default port.
func checkPostgres(p *Postgres) error {
	if p.Host == "" {
		if *p != (Postgres{}) {
			return errors.New("host is empty, so the other settings would be ignored")
		}
		return nil
	}
	if p.Port == 0 {
		p.Port = 5432
	}
	switch {
	case p.Port < 1 || p.Port > 65535:
		return fmt.Errorf("port %d is not a TCP port", p.Port)
	case p.Database == "":
		return errors.New("database is empty")
	case p.User == "":
		return errors.New("user is empty")
	case !slices.Contains(sslModes, p.SSLMode):
		return fmt.Errorf("sslMode %q is not one of %s", p.SSLMode, strings.Join(sslModes[1:], ", "))
	}
	return nil
}

// LoadSecrets reads the secret config file.
func LoadSecrets(path string) (Secrets, error) {
	var secrets Secrets
	if err := decode(path, &secrets); err != nil {
		var wrongType *json.UnmarshalTypeError
		if errors.As(err, &wrongType) {
			// The decoder's own message quotes the value.
			return Secrets{}, fmt.Errorf("parse %s: %s is not a string", path, wrongType.Field)
		}
		return Secrets{}, err
	}
	if store := secrets.ObjectStore; (store.AccessKey == "") != (store.SecretKey == "") {
		return Secrets{}, errors.New("objectStore: set both accessKey and secretKey, or neither")
	}
	return secrets, nil
}

// hostName matches a DNS name. The external address ends up in a shell command
// that people copy, so nothing else may pass.
var hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// pathPrefix matches the path of an external address, without a trailing slash.
var pathPrefix = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)*$`)

// ParseExternalAddress parses the address member clusters reach the hub at: a
// host with an optional scheme, port and path prefix. Without a scheme it means
// HTTPS. The result has no trailing slash.
func ParseExternalAddress(value string) (*url.URL, error) {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	segments := strings.Split(path, "/")
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("scheme %q is not http or https", u.Scheme)
	case u.Hostname() == "":
		return nil, errors.New("the host is missing")
	case !hostName.MatchString(u.Hostname()) && net.ParseIP(u.Hostname()) == nil:
		return nil, fmt.Errorf("host %q is not a host name or an IP address", u.Hostname())
	case u.User != nil, u.RawQuery != "", u.Fragment != "":
		return nil, errors.New("only a scheme, a host, a port and a path are allowed")
	case !pathPrefix.MatchString(path), slices.Contains(segments, "."), slices.Contains(segments, ".."):
		return nil, fmt.Errorf("path %q may hold only letters, digits, dots, dashes and underscores", u.Path)
	}
	u.Path, u.RawPath = path, ""
	return u, nil
}
