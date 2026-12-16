package docker

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/api/types/image"
)

func TestSuccessfulBuildOutputIsNoError(t *testing.T) {
	out := `{"stream":"Step 1/2 : FROM busybox\n"}
{"aux":{"ID":"sha256:4b6c"}}
{"stream":"Successfully tagged hangar-runner:2.330.0\n"}
`
	id, err := readBuildOutput(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if id != "sha256:4b6c" {
		t.Fatalf("id = %q, want the built image's ID", id)
	}
}

func TestFailedBuildIsUnavailableWithTheOutputsLastLines(t *testing.T) {
	var out strings.Builder
	for i := range 30 {
		fmt.Fprintf(&out, "{\"stream\":\"line %d\\n\"}\n", i)
	}
	out.WriteString(`{"errorDetail":{"code":1,"message":"The command '/bin/sh -c exit 1' returned a non-zero code: 1"}}` + "\n")
	_, err := readBuildOutput(strings.NewReader(out.String()))
	if !failure.Is(err, failure.Unavailable) {
		t.Fatalf("err = %v, want UNAVAILABLE", err)
	}
	failed := failure.As(err)
	if !strings.Contains(failed.Message, "returned a non-zero code") {
		t.Errorf("message = %q, want the builder's error", failed.Message)
	}
	lines := failed.Details["output"].([]string)
	if len(lines) != buildOutputLines || lines[len(lines)-1] != "line 29" {
		t.Errorf("output = %q, want the last %d lines", lines, buildOutputLines)
	}
}

func TestBuildOutputThatEndsBeforeTheImageIsBuiltIsUnavailable(t *testing.T) {
	for _, out := range []string{
		"{\"stream\":\"Step 1/2\"}\n",
		"{\"stream\":\"Step 1/2\"}\nnot json",
	} {
		if _, err := readBuildOutput(strings.NewReader(out)); !failure.Is(err, failure.Unavailable) {
			t.Errorf("%q: err = %v, want UNAVAILABLE", out, err)
		}
	}
}

func TestImageIsReadFromItsLabels(t *testing.T) {
	builtAt := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	summary := image.Summary{ID: "sha256:abc", Labels: map[string]string{
		labelRunnerVersion: "2.330.0",
		labelBuiltAt:       builtAt.Format(time.RFC3339Nano),
	}}
	got, ok := imageFrom("hangar-runner", summary)
	if !ok {
		t.Fatal("want an image")
	}
	if got.Reference != "hangar-runner:2.330.0" || got.ID != "sha256:abc" || got.RunnerVersion != "2.330.0" || !got.BuiltAt.Equal(builtAt) {
		t.Fatalf("image = %+v", got)
	}
	delete(summary.Labels, labelBuiltAt)
	if _, ok := imageFrom("hangar-runner", summary); ok {
		t.Fatal("an image without a build time is not a runner image hangar built")
	}
}

func TestRunnerVersionMustBeAnImageTag(t *testing.T) {
	for _, version := range []string{"", "2.330.0/../x", "a b", strings.Repeat("1", 129)} {
		if err := validateRunnerVersion(version); !failure.Is(err, failure.InvalidArgument) {
			t.Errorf("version %q: err = %v, want INVALID_ARGUMENT", version, err)
		}
	}
	if err := validateRunnerVersion("2.330.0"); err != nil {
		t.Errorf("2.330.0: %v", err)
	}
}
