// Package config reads the service's configuration, /etc/hangar/config.toml.
// deploy/config.toml is the documented reference: every key with its default.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// DefaultPath is where the package installs the configuration.
const DefaultPath = "/etc/hangar/config.toml"

// Config is the service's configuration with defaults applied.
type Config struct {
	GitHub  GitHub
	Service Service
	SSH     SSH
	Pool    Pool
}

// GitHub names the App hangar acts as.
type GitHub struct {
	AppClientID    string
	InstallationID int64
	Owner          string
	PrivateKeyFile string
}

// PrivateKeyPath is the App's private key file: PrivateKeyFile, or the
// systemd credential github-app-key when that is empty.
func (g GitHub) PrivateKeyPath() string {
	if g.PrivateKeyFile != "" {
		return g.PrivateKeyFile
	}
	return filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), "github-app-key")
}

// Service locates the service's socket and state.
type Service struct {
	Socket    string
	StateDir  string
	StopGrace time.Duration
}

// SSH configures the service's SSH server.
type SSH struct {
	Listen string
}

// Pool is the one pool of job slots every enrolled repository shares.
type Pool struct {
	Label       string
	Variable    string
	Engine      string
	Slots       int
	MemoryBytes int64
	CPUs        float64
	Processes   int64
	JobTimeout  time.Duration
	Image       string
	Network     string
}

// Load reads and validates the configuration file at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// file mirrors config.toml; durations and sizes stay strings until validated.
type file struct {
	GitHub struct {
		AppClientID    string `toml:"app_client_id"`
		InstallationID int64  `toml:"installation_id"`
		Owner          string `toml:"owner"`
		PrivateKeyFile string `toml:"private_key_file"`
	} `toml:"github"`
	Service struct {
		Socket    string `toml:"socket"`
		StateDir  string `toml:"state_dir"`
		StopGrace string `toml:"stop_grace"`
	} `toml:"service"`
	SSH struct {
		Listen string `toml:"listen"`
	} `toml:"ssh"`
	Pool struct {
		Label      string  `toml:"label"`
		Variable   string  `toml:"variable"`
		Engine     string  `toml:"engine"`
		Slots      int     `toml:"slots"`
		Memory     string  `toml:"memory"`
		CPUs       float64 `toml:"cpus"`
		Processes  int64   `toml:"processes"`
		JobTimeout string  `toml:"job_timeout"`
		Image      string  `toml:"image"`
		Network    string  `toml:"network"`
	} `toml:"pool"`
}

func defaults() file {
	var f file
	f.GitHub.Owner = "markmals"
	f.Service.Socket = DefaultSocket
	f.Service.StateDir = "/var/lib/hangar"
	f.Service.StopGrace = "10m"
	f.SSH.Listen = ":2222"
	f.Pool.Label = "tangerine"
	f.Pool.Variable = "LINUX_RUNNER"
	f.Pool.Engine = "docker"
	f.Pool.Slots = 2
	f.Pool.Memory = "6GiB"
	f.Pool.CPUs = 10
	f.Pool.Processes = 4096
	f.Pool.JobTimeout = "6h"
	f.Pool.Image = "hangar-runner"
	f.Pool.Network = "hangar-runners"
	return f
}

// Parse validates a configuration document and applies defaults. Unknown keys
// are errors, so a misspelled key never silently keeps its default.
func Parse(data []byte) (Config, error) {
	f := defaults()
	decoder := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields()
	if err := decoder.Decode(&f); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return Config{}, fmt.Errorf("unknown key: %s", strict.String())
		}
		return Config{}, err
	}
	return f.validate()
}

var (
	labelPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	variablePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

func (f file) validate() (Config, error) {
	var problems []string
	problem := func(key, format string, args ...any) {
		problems = append(problems, key+": "+fmt.Sprintf(format, args...))
	}

	if f.GitHub.AppClientID == "" {
		problem("github.app_client_id", "required: the App's client ID")
	}
	if f.GitHub.InstallationID <= 0 {
		problem("github.installation_id", "required: the ID of the App's installation")
	}
	if f.GitHub.Owner == "" {
		problem("github.owner", "required")
	}
	stopGrace, err := time.ParseDuration(f.Service.StopGrace)
	if err != nil || stopGrace < 0 {
		problem("service.stop_grace", "%q is not a duration such as \"10m\"", f.Service.StopGrace)
	}
	if !labelPattern.MatchString(f.Pool.Label) {
		problem("pool.label", "%q must be lowercase letters, digits and hyphens", f.Pool.Label)
	}
	if !variablePattern.MatchString(f.Pool.Variable) {
		problem("pool.variable", "%q is not an Actions variable name", f.Pool.Variable)
	}
	if f.Pool.Slots < 1 {
		problem("pool.slots", "must be at least 1")
	}
	memory, err := parseBytes(f.Pool.Memory)
	if err != nil {
		problem("pool.memory", "%v", err)
	}
	if f.Pool.CPUs <= 0 {
		problem("pool.cpus", "must be positive")
	}
	if f.Pool.Processes < 1 {
		problem("pool.processes", "must be at least 1")
	}
	jobTimeout, err := time.ParseDuration(f.Pool.JobTimeout)
	if err != nil || jobTimeout <= 0 {
		problem("pool.job_timeout", "%q is not a duration such as \"6h\"", f.Pool.JobTimeout)
	}
	if f.Pool.Image == "" {
		problem("pool.image", "required")
	}
	if f.Pool.Network == "" {
		problem("pool.network", "required")
	}
	if len(problems) > 0 {
		return Config{}, errors.New(strings.Join(problems, "; "))
	}

	return Config{
		GitHub: GitHub{
			AppClientID:    f.GitHub.AppClientID,
			InstallationID: f.GitHub.InstallationID,
			Owner:          f.GitHub.Owner,
			PrivateKeyFile: f.GitHub.PrivateKeyFile,
		},
		Service: Service{Socket: f.Service.Socket, StateDir: f.Service.StateDir, StopGrace: stopGrace},
		SSH:     SSH{Listen: f.SSH.Listen},
		Pool: Pool{
			Label:       f.Pool.Label,
			Variable:    f.Pool.Variable,
			Engine:      f.Pool.Engine,
			Slots:       f.Pool.Slots,
			MemoryBytes: memory,
			CPUs:        f.Pool.CPUs,
			Processes:   f.Pool.Processes,
			JobTimeout:  jobTimeout,
			Image:       f.Pool.Image,
			Network:     f.Pool.Network,
		},
	}, nil
}

var byteUnits = map[string]int64{"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30}

func parseBytes(text string) (int64, error) {
	for unit, size := range byteUnits {
		number, found := strings.CutSuffix(text, unit)
		if !found {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(number), 10, 64)
		if err != nil || n <= 0 {
			break
		}
		return n * size, nil
	}
	return 0, fmt.Errorf("%q is not a size such as \"6GiB\"", text)
}
