package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/state"
)

// imageHolder is the runner image new runners start from.
type imageHolder struct {
	mu      sync.Mutex
	current *engine.Image
}

func (s *Service) currentImage() *engine.Image {
	s.image.mu.Lock()
	defer s.image.mu.Unlock()
	return s.image.current
}

// setImage makes an image current; the slots open once one exists.
func (s *Service) setImage(current *engine.Image) {
	s.image.mu.Lock()
	s.image.current = current
	s.image.mu.Unlock()
	s.slots.setImageReady(current != nil)
}

func (s server) GetImage(ctx context.Context, request api.GetImageRequestObject) (api.GetImageResponseObject, error) {
	current := s.currentImage()
	if current == nil {
		return nil, failure.New(failure.NotFound, "no runner image has been built yet").Suggest("hangar image build")
	}
	return api.GetImage200JSONResponse(imageView(*current)), nil
}

func (s server) BuildImage(ctx context.Context, request api.BuildImageRequestObject) (api.BuildImageResponseObject, error) {
	who, err := requireActor(ctx)
	if err != nil {
		return nil, err
	}
	dryRun := isSet(request.Params.DryRun)
	s.building.Lock()
	defer s.building.Unlock()
	update, err := s.updateImage(ctx, who, !dryRun)
	if err != nil {
		return nil, err
	}
	receipt := api.ImageBuildReceipt{
		DryRun:        dryRun,
		Outcome:       api.AlreadyCurrent,
		RunnerVersion: update.runnerVersion,
		Changes:       []api.Change{},
		Actor:         apiActor(who),
	}
	if update.image != nil {
		receipt.Image = new(imageView(*update.image))
	}
	if update.change != nil {
		receipt.Outcome = api.Built
		receipt.Changes = append(receipt.Changes, *update.change)
	}
	return api.BuildImage200JSONResponse(receipt), nil
}

type imageUpdate struct {
	runnerVersion string
	// image is current after the update; nil in a dry run that would build.
	image *engine.Image
	// change is the build the update made or would make.
	change *api.Change
}

// updateImage makes the image for the latest actions/runner release current,
// building it when apply is set and none exists. The caller holds s.building.
func (s *Service) updateImage(ctx context.Context, who actor.Actor, apply bool) (imageUpdate, error) {
	latest, err := s.rest.LatestRunnerVersion(ctx)
	if err != nil {
		return imageUpdate{}, err
	}
	update := imageUpdate{runnerVersion: latest}
	if current := s.currentImage(); current != nil && !newerVersion(latest, current.RunnerVersion) {
		update.image = current
		return update, nil
	}
	found, err := s.images.Find(ctx, latest)
	if err != nil {
		return update, err
	}
	if found != nil {
		if apply {
			s.setImage(found)
		}
		update.image = found
		return update, nil
	}
	reference := s.config.Pool.Image + ":" + latest
	update.change = &api.Change{Action: api.BuildImage, Detail: "build " + reference}
	if !apply {
		return update, nil
	}
	built, err := s.images.Build(ctx, latest)
	if err != nil {
		return update, err
	}
	s.setImage(&built)
	update.image = &built
	s.recordEvent(state.EventImage, "", "built "+built.Reference)
	return update, s.recordChange(ctx, who, reference, *update.change)
}

// refreshImageDaily keeps the image on the latest actions/runner release:
// now, then once a day.
func (s *Service) refreshImageDaily(ctx context.Context) {
	ticker := time.NewTicker(imageRefreshInterval)
	defer ticker.Stop()
	for {
		s.refreshImage(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) refreshImage(ctx context.Context) {
	s.building.Lock()
	defer s.building.Unlock()
	if _, err := s.updateImage(ctx, serviceActor, true); err != nil && ctx.Err() == nil {
		s.recordEvent(state.EventError, "", fmt.Sprintf("could not update the runner image: %v", err))
	}
}

// newerVersion reports whether candidate is a later actions/runner version
// than current.
func newerVersion(candidate, current string) bool {
	a, aOK := parseVersion(candidate)
	b, bOK := parseVersion(current)
	if !aOK || !bOK {
		return candidate != current
	}
	return slices.Compare(a, b) > 0
}

func parseVersion(version string) ([]int, bool) {
	var parts []int
	for _, field := range strings.Split(version, ".") {
		number, err := strconv.Atoi(field)
		if err != nil {
			return nil, false
		}
		parts = append(parts, number)
	}
	return parts, true
}

func imageView(image engine.Image) api.Image {
	return api.Image{Reference: image.Reference, Id: image.ID, RunnerVersion: image.RunnerVersion, BuiltAt: image.BuiltAt}
}
