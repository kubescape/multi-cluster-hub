// Package config loads the hub configuration from a JSON file.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
)

const (
	DefaultPath          = "/etc/config/config.json"
	defaultListenAddress = ":8080"
	defaultLogLevel      = "info"
	defaultLoggerName    = "pretty"
)

type Config struct {
	ListenAddress string `json:"listenAddress"`
	LogLevel      string `json:"logLevel"`
	LoggerName    string `json:"loggerName"`
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()

	cfg := Config{
		ListenAddress: defaultListenAddress,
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
	if helpers.ToLevel(cfg.LogLevel) == helpers.UnknownLevel {
		return Config{}, fmt.Errorf("logLevel: unknown level %q", cfg.LogLevel)
	}
	if !slices.Contains(logger.ListLoggersNames(), cfg.LoggerName) {
		return Config{}, fmt.Errorf("loggerName: unknown logger %q", cfg.LoggerName)
	}
	return cfg, nil
}
