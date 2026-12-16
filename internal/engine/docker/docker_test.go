package docker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/client"
)

func TestOpenFailsUnavailableWhenDockerDoesNotAnswer(t *testing.T) {
	_, err := Open(t.Context(), Config{
		Pool:            "tangerine",
		Network:         "hangar-runners",
		ImageRepository: "hangar-runner",
		Dockerfile:      []byte(testDockerfile),
		Host:            "unix:///tmp/hangar-test-" + uniqueID() + ".sock",
	})
	if !failure.Is(err, failure.Unavailable) {
		t.Fatalf("err = %v, want UNAVAILABLE", err)
	}
	if len(failure.As(err).Suggestions) == 0 {
		t.Error("want a suggestion for starting Docker")
	}
}

func TestOpenRefusesAnIncompleteConfig(t *testing.T) {
	complete := Config{Pool: "tangerine", Network: "hangar-runners", ImageRepository: "hangar-runner", Dockerfile: []byte(testDockerfile)}
	for field, blank := range map[string]func(*Config){
		"pool":            func(c *Config) { c.Pool = "" },
		"network":         func(c *Config) { c.Network = "" },
		"imageRepository": func(c *Config) { c.ImageRepository = "" },
		"dockerfile":      func(c *Config) { c.Dockerfile = nil },
	} {
		cfg := complete
		blank(&cfg)
		_, err := Open(t.Context(), cfg)
		if !failure.Is(err, failure.InvalidArgument) || failure.As(err).Details["field"] != field {
			t.Errorf("without %s: err = %v, want INVALID_ARGUMENT naming it", field, err)
		}
	}
}

func TestRunnerExitIsReportedWithItsExitCode(t *testing.T) {
	f := newFixture(t)
	image := f.runnerImage(t)
	runner, err := f.docker.Start(t.Context(), f.spec(f.pool+"-exit", image, "exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	if runner.Name != f.pool+"-exit" || runner.ID == "" || runner.Labels[engine.LabelPool] != f.pool {
		t.Errorf("runner = %+v, want its name, ID and pool label", runner)
	}
	exit := nextExit(t, f.docker)
	if exit.Name != runner.Name || exit.ID != runner.ID || exit.ExitCode != 3 || exit.Error != "" {
		t.Fatalf("exit = %+v, want %s exiting with 3", exit, runner.Name)
	}
}

func TestRemovingARunningRunnerReportsItsExitOnce(t *testing.T) {
	f := newFixture(t)
	image := f.runnerImage(t)
	runner, err := f.docker.Start(t.Context(), f.spec(f.pool+"-sleeper", image, "sleep 300"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.docker.Remove(t.Context(), runner.Name); err != nil {
		t.Fatal(err)
	}
	if exit := nextExit(t, f.docker); exit.Name != runner.Name {
		t.Fatalf("exit = %+v, want %s", exit, runner.Name)
	}
	if err := f.docker.Remove(t.Context(), runner.Name); err != nil {
		t.Fatalf("removing it again: %v, want no error", err)
	}
	select {
	case exit := <-f.docker.Exits():
		t.Fatalf("second exit %+v, want exactly one", exit)
	case <-time.After(time.Second):
	}
	runners, err := f.docker.List(t.Context())
	if err != nil || len(runners) != 0 {
		t.Fatalf("runners %+v err %v, want none left", runners, err)
	}
}

func TestClosingStopsWatchingAndLeavesRunnersRunning(t *testing.T) {
	f := newFixture(t)
	image := f.runnerImage(t)
	runner, err := f.docker.Start(t.Context(), f.spec(f.pool+"-left", image, "sleep 300"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.docker.Close(); err != nil {
		t.Fatal(err)
	}
	inspected, err := f.client.ContainerInspect(t.Context(), runner.ID, client.ContainerInspectOptions{})
	if err != nil || !inspected.Container.State.Running {
		t.Fatalf("runner state %+v err %v, want it still running", inspected.Container.State, err)
	}
	if _, err := f.docker.Start(t.Context(), f.spec(f.pool+"-late", image, "exit 0")); err == nil {
		t.Fatal("want a closed engine to refuse new runners")
	}
}

func TestRemovingARunnerThatDoesNotExistIsNotAnError(t *testing.T) {
	f := newFixture(t)
	if err := f.docker.Remove(t.Context(), f.pool+"-absent"); err != nil {
		t.Fatal(err)
	}
}

func TestListReturnsOnlyThisPoolsRunnersRunningOrExited(t *testing.T) {
	f := newFixture(t)
	image := f.runnerImage(t)
	other := f.open(t, f.pool+"-other")
	if _, err := f.docker.Start(t.Context(), f.spec(f.pool+"-done", image, "exit 0")); err != nil {
		t.Fatal(err)
	}
	nextExit(t, f.docker)
	if _, err := f.docker.Start(t.Context(), f.spec(f.pool+"-busy", image, "sleep 300")); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Start(t.Context(), f.spec(f.pool+"-elsewhere", image, "sleep 300")); err != nil {
		t.Fatal(err)
	}
	runners, err := f.docker.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range runners {
		names = append(names, r.Name)
		if r.Labels[engine.LabelRepository] != "markmals/hangar-test" || r.StartedAt.IsZero() {
			t.Errorf("runner = %+v, want its labels and start time", r)
		}
	}
	slices.Sort(names)
	if want := []string{f.pool + "-busy", f.pool + "-done"}; !slices.Equal(names, want) {
		t.Fatalf("runners = %q, want %q", names, want)
	}
}

func TestFailedStartLeavesNothingBehindAndNeverCarriesTheJITConfig(t *testing.T) {
	f := newFixture(t)
	f.runnerImage(t) // pulls busybox, which has no runner user
	for _, tc := range []struct{ name, image string }{
		{"create", f.repo + ":0.0.0"},
		{"start", "busybox:1.37"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := f.spec(f.pool+"-"+tc.name, tc.image, "secret-jit-config-value")
			_, err := f.docker.Start(t.Context(), spec)
			if err == nil {
				t.Fatalf("want an error starting from %s", tc.image)
			}
			if strings.Contains(err.Error(), spec.JITConfig) {
				t.Fatalf("error carries the JIT configuration: %v", err)
			}
			runners, err := f.docker.List(t.Context())
			if err != nil || len(runners) != 0 {
				t.Fatalf("runners = %+v err %v, want a failed start to leave nothing behind", runners, err)
			}
		})
	}
}

func TestOpeningAgainKeepsTheRunnerNetwork(t *testing.T) {
	f := newFixture(t)
	before, err := f.client.NetworkInspect(t.Context(), f.network, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f.open(t, f.pool)
	after, err := f.client.NetworkInspect(t.Context(), f.network, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if before.Network.ID != after.Network.ID {
		t.Fatalf("network %s replaced by %s, want it kept", before.Network.ID, after.Network.ID)
	}
	if problems := networkProblems(after.Network, f.bridge); len(problems) != 0 {
		t.Fatalf("problems = %q", problems)
	}
}

func TestOpenRefusesARunnerNetworkWithOtherSettings(t *testing.T) {
	f := &fixture{host: dockerHost(t)}
	id := uniqueID()
	f.network, f.bridge, f.repo, f.pool = "hangar-test-"+id, "hgt"+id, "hangar-test-"+id, "hangar-test-"+id
	cli, err := client.New(client.WithHost(f.hostOrDefault()))
	if err != nil {
		t.Fatal(err)
	}
	f.client = cli
	t.Cleanup(func() { f.removeEverything(t) })
	opts := networkCreateOptions(f.bridge)
	opts.Options[optionEnableICC] = "true"
	if _, err := cli.NetworkCreate(t.Context(), f.network, opts); err != nil {
		t.Fatal(err)
	}
	_, err = open(t.Context(), f.config(f.pool), f.bridge)
	if !failure.Is(err, failure.PreconditionFailed) {
		t.Fatalf("err = %v, want PRECONDITION_FAILED", err)
	}
	suggestions := strings.Join(failure.As(err).Suggestions, "\n")
	if !strings.Contains(suggestions, "docker network rm "+f.network) {
		t.Fatalf("suggestions = %q, want the network removed", suggestions)
	}
}

func TestBuiltImagesAreFoundByRunnerVersionAndTheNewestIsCurrent(t *testing.T) {
	f := newFixture(t)
	none, err := f.docker.Current(t.Context())
	if err != nil || none != nil {
		t.Fatalf("current = %+v err %v, want none before a build", none, err)
	}
	first, err := f.docker.Build(t.Context(), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.docker.Build(t.Context(), "2.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if first.Reference != f.repo+":1.0.0" || first.RunnerVersion != "1.0.0" || !second.BuiltAt.After(first.BuiltAt) {
		t.Fatalf("first %+v second %+v", first, second)
	}
	current, err := f.docker.Current(t.Context())
	if err != nil || current == nil || *current != second {
		t.Fatalf("current = %+v err %v, want %+v", current, err, second)
	}
	found, err := f.docker.Find(t.Context(), "1.0.0")
	if err != nil || found == nil || *found != first {
		t.Fatalf("found = %+v err %v, want %+v", found, err, first)
	}
	missing, err := f.docker.Find(t.Context(), "3.0.0")
	if err != nil || missing != nil {
		t.Fatalf("missing = %+v err %v, want none", missing, err)
	}
}

func TestFailedImageBuildIsUnavailableWithItsOutput(t *testing.T) {
	f := newFixture(t)
	f.docker.cfg.Dockerfile = []byte("FROM busybox:1.37\nRUN echo about to fail && exit 7\n")
	_, err := f.docker.Build(t.Context(), "1.0.0")
	if !failure.Is(err, failure.Unavailable) {
		t.Fatalf("err = %v, want UNAVAILABLE", err)
	}
	output := failure.As(err).Details["output"].([]string)
	if !slices.ContainsFunc(output, func(line string) bool { return strings.Contains(line, "about to fail") }) {
		t.Fatalf("output = %q, want the failing step's output", output)
	}
}
