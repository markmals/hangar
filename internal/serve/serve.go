// Package serve assembles the service from its configuration: the GitHub
// adapters, the engine, the state database, the SSH server and the local
// socket. `hangar service run` calls Run.
package serve

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/sync/errgroup"

	"github.com/markmals/hangar"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/engine/docker"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/listen"
	"github.com/markmals/hangar/internal/service"
	"github.com/markmals/hangar/internal/sshserver"
	"github.com/markmals/hangar/internal/state"
)

// Run loads the configuration at configPath and serves until ctx ends, logging
// JSON lines to logs.
func Run(ctx context.Context, configPath string, logs io.Writer) error {
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	adapters, err := openGitHub(cfg.GitHub)
	if err != nil {
		return err
	}
	runners, err := docker.Open(ctx, docker.Config{
		Pool:            cfg.Pool.Label,
		Network:         cfg.Pool.Network,
		ImageRepository: cfg.Pool.Image,
		Dockerfile:      hangar.RunnerDockerfile,
		Limits:          engine.Limits{MemoryBytes: cfg.Pool.MemoryBytes, CPUs: cfg.Pool.CPUs, Processes: cfg.Pool.Processes},
	})
	if err != nil {
		return err
	}
	defer runners.Close()
	store, err := state.Open(filepath.Join(cfg.Service.StateDir, "hangar.sqlite3"))
	if err != nil {
		return err
	}
	defer store.Close()

	// The SSH server and the service need each other: the server serves the
	// service's API, and GET /info reports the server's host key.
	var svc *service.Service
	sshServer, err := sshserver.New(sshserver.Config{
		Listen:      cfg.SSH.Listen,
		HostKeyPath: filepath.Join(cfg.Service.StateDir, "ssh_host_ed25519_key"),
		Authorize: func(ctx context.Context, key gossh.PublicKey) (string, bool) {
			return svc.Authorize(ctx, key)
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { svc.Handler().ServeHTTP(w, r) }),
		Logger:  logger,
	})
	if err != nil {
		return err
	}
	hostKey := sshServer.HostKey()
	svc, err = service.New(service.Deps{
		Config:    cfg,
		REST:      adapters.rest,
		ScaleSets: adapters.scaleSets,
		Engine:    runners,
		Images:    runners,
		Checker:   runners,
		State:     store,
		SSH:       api.SSHInfo{Address: cfg.SSH.Listen, HostKeyType: hostKey.Type(), HostKeyFingerprint: gossh.FingerprintSHA256(hostKey)},
		Logger:    logger,
	})
	if err != nil {
		return err
	}
	socket, err := listen.Socket(cfg.Service.Socket)
	if err != nil {
		return err
	}

	logger.Info("hangar service starting", "pool", cfg.Pool.Label, "socket", cfg.Service.Socket, "ssh", cfg.SSH.Listen)
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return svc.Run(ctx) })
	group.Go(func() error { return listen.Serve(ctx, socket, svc.Handler()) })
	group.Go(func() error { return sshServer.ListenAndServe(ctx) })
	return group.Wait()
}

func loadConfig(path string) (config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, failure.New(failure.InvalidArgument, "%v", err).
			With("config", path).
			Suggest("hangar docs show guides/setting-up-a-host.md")
	}
	if cfg.Pool.Engine != "docker" {
		return config.Config{}, failure.New(failure.InvalidArgument, "%s: pool.engine: %q is not an engine this build has; it has docker", path, cfg.Pool.Engine).
			With("config", path).
			With("engine", cfg.Pool.Engine)
	}
	return cfg, nil
}

type githubAdapters struct {
	rest      github.REST
	scaleSets github.ScaleSets
}

func openGitHub(cfg config.GitHub) (githubAdapters, error) {
	keyPath := cfg.PrivateKeyPath()
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return githubAdapters{}, failure.New(failure.InvalidArgument, "read the GitHub App's private key: %v", err).
			With("path", keyPath).
			Suggest("hangar docs show guides/setting-up-a-host.md")
	}
	rest, err := github.NewREST(github.RESTConfig{AppClientID: cfg.AppClientID, InstallationID: cfg.InstallationID, PrivateKeyPEM: key})
	if err != nil {
		return githubAdapters{}, err
	}
	scaleSets, err := github.NewScaleSets(github.ScaleSetsConfig{AppClientID: cfg.AppClientID, InstallationID: cfg.InstallationID, PrivateKeyPEM: key})
	if err != nil {
		return githubAdapters{}, err
	}
	return githubAdapters{rest: rest, scaleSets: scaleSets}, nil
}
