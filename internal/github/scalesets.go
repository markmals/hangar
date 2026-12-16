package github

import (
	"cmp"
	"context"
	"strings"
	"sync"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
)

// defaultRunnerGroupID is the runner group every repository has.
const defaultRunnerGroupID = 1

// ScaleSetsConfig configures the scale set adapter.
type ScaleSetsConfig struct {
	AppClientID    string
	InstallationID int64
	PrivateKeyPEM  []byte
	// GitHubURL is GitHub's web root; empty means https://github.com.
	GitHubURL string
	// HTTPClient sends every request; nil means the scaleset module's
	// default. It must let a request run for scaleset.MessagePollTimeout,
	// the length of a message long poll.
	HTTPClient scaleset.HTTPClient
}

// scaleSets keeps one scaleset client per repository: a client is bound to
// one registration scope and caches that scope's tokens.
type scaleSets struct {
	githubURL      string
	installationID int64
	appJWT         scaleset.JWTProvider
	http           scaleset.HTTPClient

	mu      sync.Mutex
	clients map[string]*scaleset.Client
}

// NewScaleSets returns the runner scale set service as the App's
// installation sees it.
func NewScaleSets(cfg ScaleSetsConfig) (ScaleSets, error) {
	key, err := parseAppKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, err
	}
	inner := cfg.HTTPClient
	if inner == nil {
		inner = scaleset.NewHTTPClient(scaleset.HTTPClientConfig{})
	}
	return &scaleSets{
		githubURL:      strings.TrimSuffix(cmp.Or(cfg.GitHubURL, "https://github.com"), "/"),
		installationID: cfg.InstallationID,
		appJWT: scaleset.JWTProviderFunc(func(context.Context) (string, error) {
			return signAppJWT(cfg.AppClientID, key, time.Now())
		}),
		http:    answerRecorder{inner: inner},
		clients: map[string]*scaleset.Client{},
	}, nil
}

func (s *scaleSets) client(repository string) (*scaleset.Client, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, failure.New(failure.InvalidArgument, "repository %q is not owner/name", repository).
			With("repository", repository)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if client, ok := s.clients[repository]; ok {
		return client, nil
	}
	client, err := scaleset.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: s.githubURL + "/" + repository,
		InstallationID:  s.installationID,
		SystemInfo: scaleset.SystemInfo{
			System: "hangar", Version: buildinfo.Version, CommitSHA: buildinfo.Commit, Subsystem: "service",
		},
	}, s.appJWT, scaleset.WithHTTPClient(s.http))
	if err != nil {
		return nil, failure.New(failure.Internal, "scale set client for %s: %v", repository, err)
	}
	s.clients[repository] = client
	return client, nil
}

// call runs one operation on the repository's client and classifies its
// failure.
func (s *scaleSets) call(ctx context.Context, repository string, operation func(context.Context, *scaleset.Client) error) error {
	client, err := s.client(repository)
	if err != nil {
		return err
	}
	return classified(ctx, repository, func(ctx context.Context) error { return operation(ctx, client) })
}

func (s *scaleSets) Get(ctx context.Context, repository, name string) (*ScaleSet, error) {
	var found *ScaleSet
	err := s.call(ctx, repository, func(ctx context.Context, client *scaleset.Client) error {
		set, err := client.GetRunnerScaleSet(ctx, defaultRunnerGroupID, name)
		if set != nil {
			found = &ScaleSet{ID: set.ID, Name: set.Name, Statistics: set.Statistics}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

func (s *scaleSets) Create(ctx context.Context, repository, name string) (ScaleSet, error) {
	var created ScaleSet
	err := s.call(ctx, repository, func(ctx context.Context, client *scaleset.Client) error {
		set, err := client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
			Name:          name,
			RunnerGroupID: defaultRunnerGroupID,
			Labels:        []scaleset.Label{{Name: name}},
			RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true},
		})
		if set != nil {
			created = ScaleSet{ID: set.ID, Name: set.Name}
		}
		return err
	})
	return created, err
}

func (s *scaleSets) Delete(ctx context.Context, repository string, id int) error {
	err := s.call(ctx, repository, func(ctx context.Context, client *scaleset.Client) error {
		return client.DeleteRunnerScaleSet(ctx, id)
	})
	if failure.Is(err, failure.NotFound) {
		return nil
	}
	return err
}

func (s *scaleSets) OpenSession(ctx context.Context, repository string, id int, owner string) (Session, error) {
	var opened *scaleset.MessageSessionClient
	err := s.call(ctx, repository, func(ctx context.Context, client *scaleset.Client) (err error) {
		opened, err = client.MessageSessionClient(ctx, id, owner)
		return err
	})
	if failure.Is(err, failure.Conflict) {
		return nil, failure.New(failure.Conflict, "another process holds the message session of %s's scale set %d", repository, id).
			With("repository", repository).With("scaleSetId", id)
	}
	if err != nil {
		return nil, err
	}
	return &session{client: opened, repository: repository}, nil
}

func (s *scaleSets) JITConfig(ctx context.Context, repository string, id int, runnerName string) (string, error) {
	var config string
	err := s.call(ctx, repository, func(ctx context.Context, client *scaleset.Client) error {
		jit, err := client.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: runnerName, WorkFolder: "_work"}, id)
		if jit != nil {
			config = jit.EncodedJITConfig
		}
		return err
	})
	return config, err
}

// session is an open message session; its failures are classified like the
// scale set's.
type session struct {
	client     *scaleset.MessageSessionClient
	repository string
}

func (s *session) GetMessage(ctx context.Context, lastMessageID, maxCapacity int) (*scaleset.RunnerScaleSetMessage, error) {
	var message *scaleset.RunnerScaleSetMessage
	err := classified(ctx, s.repository, func(ctx context.Context) (err error) {
		message, err = s.client.GetMessage(ctx, lastMessageID, maxCapacity)
		return err
	})
	return message, err
}

func (s *session) DeleteMessage(ctx context.Context, messageID int) error {
	return classified(ctx, s.repository, func(ctx context.Context) error {
		return s.client.DeleteMessage(ctx, messageID)
	})
}

func (s *session) AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error) {
	var acquired []int64
	err := classified(ctx, s.repository, func(ctx context.Context) (err error) {
		acquired, err = s.client.AcquireJobs(ctx, requestIDs)
		return err
	})
	return acquired, err
}

func (s *session) Statistics() *scaleset.RunnerScaleSetStatistic {
	return s.client.Session().Statistics
}

func (s *session) Close(ctx context.Context) error {
	return classified(ctx, s.repository, s.client.Close)
}
