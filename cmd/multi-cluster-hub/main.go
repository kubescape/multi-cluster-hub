package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/postgres"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlite"
	"github.com/kubescape/multi-cluster-hub/internal/syncadapter"
	"github.com/kubescape/multi-cluster-hub/internal/views"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
)

// blobGrace is how old a blob must be before the sweep may remove it. A write
// takes seconds from its blob to its index entry, so nothing in flight is that old.
const blobGrace = time.Hour

// initLogger applies the log settings of the config file.
// The KS_LOGGER_* variables stay as local overrides.
func initLogger(cfg config.Config) error {
	name := cfg.LoggerName
	if os.Getenv(logger.EnvLoggerName) != "" {
		name = ""
	}
	logger.InitLogger(name)
	if os.Getenv(logger.EnvLoggerLevel) != "" {
		return nil
	}
	return logger.L().SetLevel(cfg.LogLevel)
}

// openDatabase opens Postgres when the config names a host, and the SQLite file otherwise.
func openDatabase(ctx context.Context, cfg config.Config, secrets config.Secrets) (*sqlstore.DB, error) {
	pg := cfg.Postgres
	if pg.Host == "" {
		logger.L().Info("database: SQLite", helpers.String("path", cfg.DatabasePath))
		return sqlite.Open(cfg.DatabasePath)
	}
	logger.L().Info("database: Postgres", helpers.String("host", pg.Host), helpers.String("database", pg.Database))
	return postgres.Open(ctx, postgres.Options{
		Host: pg.Host, Port: pg.Port, Database: pg.Database, User: pg.User,
		Password: secrets.Postgres.Password, SSLMode: pg.SSLMode,
	})
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "reset-token" {
		if err := resetToken(context.Background(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			if !errors.Is(err, flag.ErrHelp) {
				fmt.Fprintln(os.Stderr, "reset-token:", err)
			}
			os.Exit(1)
		}
		return
	}

	configPath := flag.String("config", config.DefaultPath, "path to the configuration file")
	secretConfigPath := flag.String("secret-config", config.DefaultSecretPath, "path to the secret configuration file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.L().Fatal("load configuration", helpers.Error(err))
	}
	if err := initLogger(cfg); err != nil {
		logger.L().Fatal("set up logging", helpers.Error(err))
	}
	secrets, err := config.LoadSecrets(*secretConfigPath)
	if err != nil {
		logger.L().Fatal("load secret configuration", helpers.Error(err))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := openDatabase(ctx, cfg, secrets)
	if err != nil {
		logger.L().Fatal("open database", helpers.Error(err))
	}
	defer db.Close()
	if err := sqlstore.Migrate(ctx, db); err != nil {
		logger.L().Fatal("migrate database", helpers.Error(err))
	}
	// The synchronizer ends a connection silent for this long, so the cluster is no longer connected.
	registry := sqlstore.NewRegistry(db, core.DefaultServerReadTimeout)
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		logger.L().Fatal("set up the index", helpers.Error(err))
	}
	blobs, err := s3store.Open(ctx, s3store.Options{
		Endpoint:  cfg.ObjectStore.Endpoint,
		Region:    cfg.ObjectStore.Region,
		Bucket:    cfg.ObjectStore.Bucket,
		AccessKey: secrets.ObjectStore.AccessKey,
		SecretKey: secrets.ObjectStore.SecretKey,
		PathStyle: cfg.ObjectStore.PathStyle,
	})
	if err != nil {
		logger.L().Fatal("open the object store", helpers.Error(err))
	}
	// CanonicalHash is the checksum the member clusters send.
	ingester, err := ingest.New(blobs, index, storageutils.CanonicalHash, extract.All())
	if err != nil {
		logger.L().Fatal("set up the ingester", helpers.Error(err))
	}
	frameworkService, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(db), frameworks.Regolibrary, catalogueOptions(cfg.Catalogue, db))
	if err != nil {
		logger.L().Fatal("load the bundled frameworks", helpers.Error(err))
	}
	logger.L().Info("bundled frameworks loaded", helpers.String("version", frameworkService.Bundled().Version))
	if frameworkService.Loading() {
		go loadCatalogue(ctx, frameworkService)
	} else {
		logger.L().Info("loading the regolibrary catalogue at run time is off")
	}
	compliance := views.NewCompliance(index, registry, frameworkService)
	vulnerabilities := views.NewVulnerabilities(index, registry)
	workloads := views.NewWorkloads(vulnerabilities, compliance)

	listener, err := net.Listen("tcp", cfg.ListenAddress)
	if err != nil {
		logger.L().Fatal("listen", helpers.Error(err))
	}
	var syncMessageLog io.Writer
	if cfg.SyncDebugLogPath != "" {
		// The file holds objects of the member clusters, so only the hub's user may read it.
		file, err := os.OpenFile(cfg.SyncDebugLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			logger.L().Fatal("open the sync debug log", helpers.Error(err))
		}
		defer file.Close()
		syncMessageLog = file
		logger.L().Warning("debug mode: every sync message is written to a file", helpers.String("path", cfg.SyncDebugLogPath))
	}
	logger.L().Info("hub started", helpers.String("address", listener.Addr().String()))
	hubToken := sqlstore.NewHubToken(db)
	if set, _, err := hubToken.Status(ctx); err != nil {
		logger.L().Fatal("read the hub token", helpers.Error(err))
	} else if !set {
		logger.L().Warning("the hub has no token yet: the first visitor of the UI sets it")
	}
	adapterOptions := syncadapter.Options{
		PassInterval: time.Duration(cfg.ReconcileInterval),
		Sweep: func(ctx context.Context, cluster hub.ClusterID) error {
			removed, err := ingester.Sweep(ctx, cluster, blobGrace)
			if removed > 0 {
				logger.L().Info("removed unused blobs", helpers.String("cluster", string(cluster)), helpers.Int("count", removed))
			}
			return err
		},
	}
	handler := server.NewHandler(server.Options{
		Settings:            sqlstore.NewSettings(db, cfg.ExternalAddress),
		Credentials:         sqlstore.NewCredentialStore(db),
		Registry:            registry,
		Objects:             ingester,
		Ingester:            ingester,
		Compliance:          compliance,
		Frameworks:          frameworkService,
		Vulnerabilities:     vulnerabilities,
		Workloads:           workloads,
		DefaultPassInterval: adapterOptions.PassInterval,
		HubToken:            hubToken,
		MetricsWithoutToken: cfg.MetricsWithoutToken,
		NewSyncAdapter:      func() adapters.Adapter { return syncadapter.New(ingester, registry, adapterOptions) },
		StoreCheck:          blobs.Check,
		SyncMessageLog:      syncMessageLog,
	})
	if err := server.Run(ctx, listener, handler); err != nil {
		logger.L().Fatal("hub stopped", helpers.Error(err))
	}
	logger.L().Info("hub stopped")
}
