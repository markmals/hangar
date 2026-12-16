package github

import (
	"cmp"
	"context"
	"crypto/rsa"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	jsonMedia  = "application/vnd.github+json"
	rawMedia   = "application/vnd.github.raw+json"
	apiVersion = "2022-11-28"
)

// RESTConfig configures the REST adapter.
type RESTConfig struct {
	AppClientID    string
	InstallationID int64
	PrivateKeyPEM  []byte
	// BaseURL is the REST API's root; empty means https://api.github.com.
	BaseURL string
	// HTTPClient sends every request; nil means a client with a one-minute
	// timeout.
	HTTPClient *http.Client
	// Now is the clock tokens are minted and cached by; nil means time.Now.
	Now func() time.Time
}

// rest is the GitHub REST API through the App's installation.
type rest struct {
	baseURL        string
	http           *http.Client
	now            func() time.Time
	clientID       string
	installationID int64
	key            *rsa.PrivateKey
	tokens         installationTokens
}

// NewREST returns the REST API as the App's installation sees it.
func NewREST(cfg RESTConfig) (REST, error) {
	key, err := parseAppKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, err
	}
	r := &rest{
		baseURL:        strings.TrimSuffix(cmp.Or(cfg.BaseURL, "https://api.github.com"), "/"),
		http:           cfg.HTTPClient,
		now:            cfg.Now,
		clientID:       cfg.AppClientID,
		installationID: cfg.InstallationID,
		key:            key,
	}
	if r.http == nil {
		r.http = &http.Client{Timeout: time.Minute}
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r, nil
}

type repositoryJSON struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Owner struct {
		Login string `json:"login"`
	} `json:"owner"`
	Visibility    string `json:"visibility"`
	Archived      bool   `json:"archived"`
	DefaultBranch string `json:"default_branch"`
}

func (j repositoryJSON) repository() Repository {
	return Repository{
		Owner:         j.Owner.Login,
		Name:          j.Name,
		ID:            j.ID,
		Visibility:    j.Visibility,
		Archived:      j.Archived,
		DefaultBranch: j.DefaultBranch,
	}
}

func (r *rest) ListRepositories(ctx context.Context) ([]Repository, error) {
	var repos []Repository
	for target := r.url("installation", "repositories") + "?per_page=100"; target != ""; {
		reply, err := r.send(ctx, http.MethodGet, target, jsonMedia, nil)
		if err != nil {
			return nil, err
		}
		if !reply.ok() {
			return nil, r.fail(reply, "")
		}
		var page struct {
			Repositories []repositoryJSON `json:"repositories"`
		}
		if err := decode(reply, http.MethodGet, target, &page); err != nil {
			return nil, err
		}
		for _, repo := range page.Repositories {
			repos = append(repos, repo.repository())
		}
		target = nextPage(reply.header.Get("Link"))
	}
	slices.SortFunc(repos, func(a, b Repository) int { return strings.Compare(a.FullName(), b.FullName()) })
	return repos, nil
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// nextPage is the URL of the next page a Link header names, or "".
func nextPage(link string) string {
	if match := nextLink.FindStringSubmatch(link); match != nil {
		return match[1]
	}
	return ""
}

func (r *rest) GetRepository(ctx context.Context, owner, name string) (Repository, error) {
	var repo repositoryJSON
	if err := r.call(ctx, http.MethodGet, r.url("repos", owner, name), owner+"/"+name, nil, &repo); err != nil {
		return Repository{}, err
	}
	return repo.repository(), nil
}

func (r *rest) LatestRunnerVersion(ctx context.Context) (string, error) {
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := r.call(ctx, http.MethodGet, r.url("repos", "actions", "runner", "releases", "latest"), "", nil, &release); err != nil {
		return "", err
	}
	return strings.TrimPrefix(release.TagName, "v"), nil
}

func (r *rest) CheckCredential(ctx context.Context) error {
	_, err := r.installationToken(ctx, true)
	return err
}
