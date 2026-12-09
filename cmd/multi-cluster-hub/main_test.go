package main

import (
	"testing"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/multi-cluster-hub/internal/config"
)

func TestInitLogger(t *testing.T) {
	tests := []struct {
		name     string
		envLevel string
		want     string
	}{
		{name: "level from the config file", want: "debug"},
		{name: "environment overrides the file", envLevel: "error", want: "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(logger.EnvLoggerName, "")
			t.Setenv(logger.EnvLoggerLevel, tt.envLevel)
			if err := initLogger(config.Config{LogLevel: "debug", LoggerName: "pretty"}); err != nil {
				t.Fatal(err)
			}
			if got := logger.L().GetLevel(); got != tt.want {
				t.Errorf("level = %q, want %q", got, tt.want)
			}
		})
	}
}
