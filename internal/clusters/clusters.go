// Package clusters holds the add and remove flows for member clusters.
package clusters

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var (
	ErrInvalidName     = errors.New("invalid cluster name")
	ErrExternalAddress = errors.New("hub external address is required")
	ErrPurgeRequired   = errors.New("purge is required")
)

const maxNameLength = 63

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

	registered, err := s.registry.List(ctx)
	if err != nil {
		return err
	}
	var cluster *hub.Cluster
	for i := range registered {
		if registered[i].Name == name {
			cluster = &registered[i]
			break
		}
	}
	if cluster == nil {
		return hub.ErrNotFound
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

func HelmCommand(externalAddress *url.URL, cluster hub.Cluster, accessKey string) string {
	server := externalAddress.Host
	if externalAddress.Scheme == "http" {
		server = "http://" + externalAddress.Host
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
