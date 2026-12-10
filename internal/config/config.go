// Package config loads the hub configuration from a JSON file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
)

const (
	DefaultPath          = "/etc/config/config.json"
	defaultListenAddress = ":8080"
	defaultDatabasePath  = "/data/hub.db"
	defaultLogLevel      = "info"
	defaultLoggerName    = "zap"
)

type Config struct {
	ListenAddress string `json:"listenAddress"`
	// ExternalAddress is where member clusters reach the hub. Empty until it is known.
	ExternalAddress string `json:"externalAddress"`
	// DatabasePath is the SQLite file. Its directory must exist.
	DatabasePath string `json:"databasePath"`
	LogLevel     string `json:"logLevel"`
	LoggerName   string `json:"loggerName"`
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()

	cfg := Config{
		ListenAddress: defaultListenAddress,
		DatabasePath:  defaultDatabasePath,
		LogLevel:      defaultLogLevel,
		LoggerName:    defaultLoggerName,
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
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
	if helpers.ToLevel(cfg.LogLevel) == helpers.UnknownLevel {
		return Config{}, fmt.Errorf("logLevel: unknown level %q", cfg.LogLevel)
	}
	if !slices.Contains(logger.ListLoggersNames(), cfg.LoggerName) {
		return Config{}, fmt.Errorf("loggerName: unknown logger %q", cfg.LoggerName)
	}
	return cfg, nil
}

// ParseExternalAddress parses the address member clusters reach the hub at:
// a host with an optional scheme and port. Without a scheme it means HTTPS.
func ParseExternalAddress(value string) (*url.URL, error) {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil {
		return nil, err
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("scheme %q is not http or https", u.Scheme)
	case u.Hostname() == "":
		return nil, errors.New("the host is missing")
	case u.User != nil, strings.Trim(u.Path, "/") != "", u.RawQuery != "", u.Fragment != "":
		return nil, errors.New("only a scheme, a host and a port are allowed")
	}
	u.Path = ""
	return u, nil
}
