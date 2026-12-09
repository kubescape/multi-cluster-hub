package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	defaults := Config{ListenAddress: ":8080", LogLevel: "info", LoggerName: "zap"}
	tests := []struct {
		name    string
		content string
		want    Config
		wantErr bool
	}{
		{name: "defaults", content: `{}`, want: defaults},
		{
			name:    "overrides",
			content: `{"listenAddress": "127.0.0.1:9000", "logLevel": "debug", "loggerName": "pretty"}`,
			want:    Config{ListenAddress: "127.0.0.1:9000", LogLevel: "debug", LoggerName: "pretty"},
		},
		{name: "missing port", content: `{"listenAddress": "localhost"}`, wantErr: true},
		{name: "unknown level", content: `{"logLevel": "loud"}`, wantErr: true},
		{name: "unknown logger", content: `{"loggerName": "fancy"}`, wantErr: true},
		{name: "unknown field", content: `{"listenAdress": ":9000"}`, wantErr: true},
		{name: "not JSON", content: `listenAddress: :9000`, wantErr: true},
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
			if cfg != tt.want {
				t.Errorf("Load() = %+v, want %+v", cfg, tt.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "config.json")); err == nil {
		t.Fatal("Load() error = nil, want an error for a missing file")
	}
}
