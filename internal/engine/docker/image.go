package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/api/types/build"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
)

const (
	labelRunnerVersion = "dev.hangar.runner-version"
	labelBuiltAt       = "dev.hangar.built-at"
	// buildOutputLines is how much of a failed build's output its error keeps.
	buildOutputLines = 20
)

// imageTag is Docker's grammar for a tag, which a runner version becomes.
var imageTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func validateRunnerVersion(version string) error {
	if !imageTag.MatchString(version) {
		return failure.New(failure.InvalidArgument, "runner version %q is not an image tag", version).With("runnerVersion", version)
	}
	return nil
}

// Build builds the runner image for runnerVersion from the embedded
// Dockerfile and tags it <repository>:<runnerVersion>.
func (d *Docker) Build(ctx context.Context, runnerVersion string) (engine.Image, error) {
	if err := validateRunnerVersion(runnerVersion); err != nil {
		return engine.Image{}, err
	}
	buildContext, err := dockerfileContext(d.cfg.Dockerfile)
	if err != nil {
		return engine.Image{}, failure.New(failure.Internal, "packing the Dockerfile: %v", err)
	}
	reference := d.cfg.ImageRepository + ":" + runnerVersion
	resp, err := d.client.ImageBuild(ctx, buildContext, client.ImageBuildOptions{
		Version:     build.BuilderV1,
		Tags:        []string{reference},
		BuildArgs:   map[string]*string{"RUNNER_VERSION": &runnerVersion},
		Labels:      map[string]string{labelRunnerVersion: runnerVersion, labelBuiltAt: time.Now().UTC().Format(time.RFC3339Nano)},
		Remove:      true,
		ForceRemove: true,
	})
	if err != nil {
		return engine.Image{}, d.failure(err, "building %s", reference)
	}
	defer resp.Body.Close()
	id, err := readBuildOutput(resp.Body)
	if err != nil {
		return engine.Image{}, failure.As(err).With("image", reference)
	}
	built, err := d.Find(ctx, runnerVersion)
	if err != nil {
		return engine.Image{}, err
	}
	if built == nil || built.ID != id {
		return engine.Image{}, failure.New(failure.Unavailable, "Docker built %s as %s but does not list it under that tag", reference, id).With("image", reference)
	}
	return *built, nil
}

// dockerfileContext is a build context holding only the Dockerfile: the image
// copies nothing from the host.
func dockerfileContext(dockerfile []byte) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "Dockerfile", Mode: 0o644, Size: int64(len(dockerfile))}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(dockerfile); err != nil {
		return nil, err
	}
	return &buf, tw.Close()
}

// readBuildOutput reads the classic builder's JSON message stream to its end
// and returns the built image's ID, or a failure with the output's last lines.
func readBuildOutput(r io.Reader) (string, error) {
	var tail []string
	var built struct{ ID string }
	keep := func(text string) {
		for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
			tail = append(tail, line)
		}
		if len(tail) > buildOutputLines {
			tail = tail[len(tail)-buildOutputLines:]
		}
	}
	decoder := json.NewDecoder(bufio.NewReader(r))
	for {
		var msg jsonstream.Message
		err := decoder.Decode(&msg)
		switch {
		case err == io.EOF && built.ID != "":
			return built.ID, nil
		case err == io.EOF:
			return "", buildFailure("the output ended before the image was built", tail)
		case err != nil:
			return "", buildFailure("reading the build output: "+err.Error(), tail)
		case msg.Error != nil:
			return "", buildFailure(msg.Error.Message, tail)
		case msg.Aux != nil:
			// The classic builder's one aux message carries the image ID.
			json.Unmarshal(*msg.Aux, &built)
		}
		if msg.Stream != "" {
			keep(msg.Stream)
		}
	}
}

func buildFailure(message string, output []string) error {
	if output == nil {
		output = []string{}
	}
	return failure.New(failure.Unavailable, "building the runner image failed: %s", message).
		With("output", output).
		Suggest("hangar image build")
}

// Current returns the newest runner image in the repository.
func (d *Docker) Current(ctx context.Context) (*engine.Image, error) {
	return d.newest(ctx, d.cfg.ImageRepository)
}

// Find returns the runner image tagged runnerVersion.
func (d *Docker) Find(ctx context.Context, runnerVersion string) (*engine.Image, error) {
	if err := validateRunnerVersion(runnerVersion); err != nil {
		return nil, err
	}
	return d.newest(ctx, d.cfg.ImageRepository+":"+runnerVersion)
}

// newest returns the most recently built runner image matching reference.
func (d *Docker) newest(ctx context.Context, reference string) (*engine.Image, error) {
	listed, err := d.client.ImageList(ctx, client.ImageListOptions{
		Filters: make(client.Filters).Add("reference", reference).Add("label", labelRunnerVersion),
	})
	if err != nil {
		return nil, d.failure(err, "listing images %s", reference)
	}
	var newest *engine.Image
	for _, summary := range listed.Items {
		img, ok := imageFrom(d.cfg.ImageRepository, summary)
		if ok && (newest == nil || img.BuiltAt.After(newest.BuiltAt)) {
			newest = &img
		}
	}
	return newest, nil
}

// imageFrom reads a runner image from the labels Build gives it.
func imageFrom(repository string, summary image.Summary) (engine.Image, bool) {
	version := summary.Labels[labelRunnerVersion]
	builtAt, err := time.Parse(time.RFC3339Nano, summary.Labels[labelBuiltAt])
	if version == "" || err != nil {
		return engine.Image{}, false
	}
	return engine.Image{
		Reference:     repository + ":" + version,
		ID:            summary.ID,
		RunnerVersion: version,
		BuiltAt:       builtAt,
	}, true
}
