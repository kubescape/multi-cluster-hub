// Package clusters holds the add and remove flows for member clusters.
package clusters

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var (
	ErrInvalidName     = errors.New("invalid cluster name")
	ErrExternalAddress = errors.New("hub external address is required")
	ErrPurgeRequired   = errors.New("purge is required")
	ErrInvalidInterval = errors.New("invalid reconciliation interval")
)

const maxNameLength = 63

// MaxInterval is the longest reconciliation interval a cluster may have of its own.
const MaxInterval = 24 * time.Hour

var namePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

type Service struct {
	registry    hub.Registry
	credentials hub.CredentialStore
	objects     hub.Ingester
}

type Added struct {
	Cluster     hub.Cluster
	AccessKey   string
	HelmCommand string
}

func New(registry hub.Registry, credentials hub.CredentialStore, objects hub.Ingester) *Service {
	return &Service{registry: registry, credentials: credentials, objects: objects}
}

func (s *Service) Add(ctx context.Context, name string, externalAddress *url.URL) (Added, error) {
	if len(name) > maxNameLength || !namePattern.MatchString(name) {
		return Added{}, ErrInvalidName
	}
	if externalAddress == nil {
		return Added{}, ErrExternalAddress
	}

	cluster, err := s.registry.Add(ctx, name)
	if err != nil {
		return Added{}, err
	}
	accessKey, err := s.credentials.Issue(ctx, cluster.ID)
	if err != nil {
		removeErr := s.registry.Remove(ctx, cluster.ID)
		if removeErr != nil {
			return Added{}, errors.Join(err, removeErr)
		}
		return Added{}, err
	}
	return Added{
		Cluster:     cluster,
		AccessKey:   accessKey,
		HelmCommand: HelmCommand(externalAddress, cluster, accessKey),
	}, nil
}

func (s *Service) Remove(ctx context.Context, name string, purge bool) error {
	if !purge {
		return ErrPurgeRequired
	}

	cluster, err := s.Get(ctx, name)
	if err != nil {
		return err
	}

	if err := s.credentials.Revoke(ctx, cluster.ID); err != nil {
		return err
	}
	if err := s.registry.Remove(ctx, cluster.ID); err != nil {
		return err
	}
	if s.objects != nil {
		if err := s.objects.Purge(ctx, cluster.ID); err != nil {
			return err
		}
	}
	return nil
}

// Get returns the cluster of that name, or hub.ErrNotFound.
func (s *Service) Get(ctx context.Context, name string) (hub.Cluster, error) {
	registered, err := s.registry.List(ctx)
	if err != nil {
		return hub.Cluster{}, err
	}
	for _, cluster := range registered {
		if cluster.Name == name {
			return cluster, nil
		}
	}
	return hub.Cluster{}, hub.ErrNotFound
}

// SetInterval sets the cluster's own reconciliation interval, written as ParseInterval reads it,
// or clears it with nil. It returns the cluster as it is then.
func (s *Service) SetInterval(ctx context.Context, name string, text *string) (hub.Cluster, error) {
	var interval *time.Duration
	if text != nil {
		parsed, err := ParseInterval(*text)
		if err != nil {
			return hub.Cluster{}, err
		}
		interval = &parsed
	}
	cluster, err := s.Get(ctx, name)
	if err != nil {
		return hub.Cluster{}, err
	}
	if err := s.registry.SetPassInterval(ctx, cluster.ID, interval); err != nil {
		return hub.Cluster{}, err
	}
	return s.registry.Get(ctx, cluster.ID)
}

// ParseInterval reads a reconciliation interval such as "30m": whole seconds from 1s to 24h,
// or "0" for only the pass at connect.
func ParseInterval(text string) (time.Duration, error) {
	interval, err := time.ParseDuration(text)
	if err != nil || interval < 0 || interval > MaxInterval || interval%time.Second != 0 {
		return 0, ErrInvalidInterval
	}
	return interval, nil
}

// FormatInterval writes an interval as ParseInterval reads it, without zero units: "1h", "1h30m", "0".
func FormatInterval(interval time.Duration) string {
	if interval == 0 {
		return "0"
	}
	text := interval.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// Interval is the time between the cluster's reconciliations: its own, or else the hub's default.
func Interval(cluster hub.Cluster, fallback time.Duration) time.Duration {
	if cluster.PassInterval != nil {
		return *cluster.PassInterval
	}
	return fallback
}

// HelmCommand keeps the path of the external address in `server`: behind a
// path prefix, the member fetches service discovery under that prefix. The chart
// takes https when `server` has no scheme, so only http is written out.
func HelmCommand(externalAddress *url.URL, cluster hub.Cluster, accessKey string) string {
	server := externalAddress.Host + externalAddress.Path
	if externalAddress.Scheme == "http" {
		server = "http://" + server
	}
	return strings.Join([]string{
		`helm upgrade --install kubescape kubescape/kubescape-operator \`,
		`  --namespace kubescape --create-namespace \`,
		`  --set clusterName=` + shellWord(cluster.Name) + ` \`,
		`  --set server=` + shellWord(server) + ` \`,
		`  --set account=` + shellWord(string(cluster.ID)) + ` \`,
		`  --set accessKey=` + shellWord(accessKey) + ` \`,
		`  --set capabilities.syncVulnerabilities=enable --set capabilities.syncConfigurationScanSummaries=enable --set synchronizer.readOnlyRBAC=true`,
	}, "\n")
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

func shellWord(value string) string {
	if plainShellWord.MatchString(value) {
		return value
	}
	return `'` + strings.ReplaceAll(value, `'`, `'\''`) + `'`
}
