package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/markmals/hangar/internal/api"
)

func TestImageBuildBuildsTheLatestReleaseThenReportsAlreadyCurrent(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.publishRunner("2.331.0")

	var receipt api.ImageBuildReceipt
	h.ok(http.MethodPost, "/v1/image/build", markMac, nil, &receipt)

	if receipt.Outcome != "built" || receipt.RunnerVersion != "2.331.0" || receipt.Image == nil || receipt.Image.Reference != "hangar-runner:2.331.0" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "build-image") || receipt.Changes[0].Detail != "build hangar-runner:2.331.0" || receipt.Actor.Name != "mark-mac" {
		t.Fatalf("receipt = %+v", receipt)
	}
	var current api.Image
	h.ok(http.MethodGet, "/v1/image", orion, nil, &current)
	if current.RunnerVersion != "2.331.0" {
		t.Fatalf("current image = %+v", current)
	}
	status := h.status()
	if len(status.Events) == 0 || status.Events[0].Kind != "image" {
		t.Fatalf("events = %+v", status.Events)
	}

	var again api.ImageBuildReceipt
	h.ok(http.MethodPost, "/v1/image/build", markMac, nil, &again)
	if again.Outcome != "already-current" || len(again.Changes) != 0 || h.images.buildCount() != 1 {
		t.Fatalf("second build = %+v, builds %d", again, h.images.buildCount())
	}
}

func TestImageBuildDryRunBuildsNothing(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.publishRunner("2.331.0")

	var receipt api.ImageBuildReceipt
	h.ok(http.MethodPost, "/v1/image/build?dryRun=true", orion, nil, &receipt)

	if !receipt.DryRun || receipt.Outcome != "built" || receipt.Image != nil || !sameActions(receipt.Changes, "build-image") {
		t.Fatalf("receipt = %+v", receipt)
	}
	if h.images.buildCount() != 0 {
		t.Fatal("a dry run built an image")
	}
	changes, _ := h.store.Changes(context.Background())
	if len(changes) != 0 {
		t.Fatalf("changes = %+v", changes)
	}
}

func TestStartupBuildsTheImageWhenNoneExists(t *testing.T) {
	h := newTestHarness(t)
	h.images.current = nil

	h.start()

	h.eventually("the image is built", func() bool { return h.svc.currentImage() != nil })
	if h.svc.currentImage().RunnerVersion != "2.330.0" {
		t.Fatalf("image = %+v", h.svc.currentImage())
	}
}

func TestStartupBuildsANewerRunnerRelease(t *testing.T) {
	h := newTestHarness(t)
	h.gh.latest = "2.331.0"

	h.start()

	h.eventually("the newer image is built", func() bool {
		image := h.svc.currentImage()
		return image != nil && image.RunnerVersion == "2.331.0"
	})
}

func TestGetImageWithoutAnImageIsNotFound(t *testing.T) {
	h := newTestHarness(t)
	h.images.current = nil
	h.images.gate = make(chan struct{})
	h.start()

	h.fail(http.MethodGet, "/v1/image", orion, nil, "NOT_FOUND", http.StatusNotFound)
}
