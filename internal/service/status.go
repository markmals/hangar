package service

import (
	"context"
	"fmt"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

func (s server) GetInfo(ctx context.Context, request api.GetInfoRequestObject) (api.GetInfoResponseObject, error) {
	return api.GetInfo200JSONResponse{
		Version:    buildinfo.Version,
		ApiVersion: buildinfo.APIVersion,
		Pool:       s.poolView(),
		Ssh:        s.ssh,
	}, nil
}

func (s *Service) poolView() api.Pool {
	pool := s.config.Pool
	return api.Pool{
		Label:    pool.Label,
		Variable: pool.Variable,
		Engine:   pool.Engine,
		Slots:    pool.Slots,
		Limits: api.Limits{
			MemoryBytes:       pool.MemoryBytes,
			Cpus:              pool.CPUs,
			Processes:         pool.Processes,
			JobTimeoutSeconds: int64(pool.JobTimeout / time.Second),
		},
	}
}

func (s server) GetServiceStatus(ctx context.Context, request api.GetServiceStatusRequestObject) (api.GetServiceStatusResponseObject, error) {
	records, err := s.recordsByName(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.state.RecentEvents(ctx, eventsShown)
	if err != nil {
		return nil, err
	}
	used, total := s.slots.usage()
	status := api.GetServiceStatus200JSONResponse{
		Version:  buildinfo.Version,
		Pool:     s.poolView(),
		Slots:    api.Slots{Total: total, Used: used},
		Sessions: s.sessionViews(records),
		Events:   make([]api.Event, 0, len(events)),
	}
	if current := s.currentImage(); current != nil {
		status.Image = new(imageView(*current))
	}
	for _, event := range events {
		status.Events = append(status.Events, api.Event{At: event.At, Kind: api.EventKind(event.Kind), Repository: nonEmpty(event.Repository), Message: event.Message})
	}
	return status, nil
}

// sessionViews lists the sessions of enrolled repositories.
func (s *Service) sessionViews(records map[string]state.Repository) []api.Session {
	views := []api.Session{}
	for _, view := range s.sessions.views() {
		record, enrolled := records[view.repository]
		if !enrolled {
			continue
		}
		views = append(views, api.Session{
			Repository: view.repository,
			ScaleSetId: view.scaleSetID,
			State:      view.state,
			Enrollment: api.SessionEnrollment(record.Enrollment),
			Since:      view.since,
			LastError:  nonEmpty(view.lastError),
		})
	}
	return views
}

func (s server) CheckHost(ctx context.Context, request api.CheckHostRequestObject) (api.CheckHostResponseObject, error) {
	checks := s.checker.CheckHost(ctx, engine.ProbeTargets{SSHPort: s.sshPort})
	checks = append(checks, s.checkCredential(ctx), s.checkSessions())
	result := api.CheckHost200JSONResponse{Status: api.HostCheckStatusPass, Checks: make([]api.Check, 0, len(checks))}
	for _, check := range checks {
		result.Checks = append(result.Checks, checkView(check))
		result.Status = worse(result.Status, check.Status)
	}
	return result, nil
}

func (s *Service) checkCredential(ctx context.Context) engine.Check {
	if err := s.rest.CheckCredential(ctx); err != nil {
		return engine.Check{Name: "credential", Status: engine.Fail, Message: err.Error(), Repair: "hangar docs show guides/setting-up-a-host.md"}
	}
	return engine.Check{Name: "credential", Status: engine.Pass, Message: "the App's installation answers"}
}

func (s *Service) checkSessions() engine.Check {
	views := s.sessions.views()
	connected := 0
	for _, view := range views {
		if view.state == api.Connected {
			connected++
		}
	}
	if connected == len(views) {
		noun := "sessions"
		if connected == 1 {
			noun = "session"
		}
		return engine.Check{Name: "service", Status: engine.Pass, Message: fmt.Sprintf("%d %s connected", connected, noun)}
	}
	return engine.Check{
		Name:    "service",
		Status:  engine.Warn,
		Message: fmt.Sprintf("%d of %d sessions connected", connected, len(views)),
		Repair:  "hangar service status",
	}
}

func checkView(check engine.Check) api.Check {
	view := api.Check{Name: api.CheckName(check.Name), Status: api.CheckStatus(check.Status), Message: check.Message, Repair: nonEmpty(check.Repair)}
	details := check.Details
	if details == nil {
		details = map[string]any{}
	}
	view.Details = &details
	return view
}

var statusRank = map[api.HostCheckStatus]int{api.HostCheckStatusPass: 0, api.HostCheckStatusWarn: 1, api.HostCheckStatusFail: 2}

func worse(current api.HostCheckStatus, check engine.CheckStatus) api.HostCheckStatus {
	candidate := api.HostCheckStatus(check)
	if statusRank[candidate] > statusRank[current] {
		return candidate
	}
	return current
}
