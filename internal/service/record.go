package service

import (
	"context"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/state"
)

// serviceActor makes the changes the service decides on its own, such as
// disabling a repository found public.
var serviceActor = actor.Actor{Type: "service", Name: "hangar"}

// recordChange writes one change to the audit log and the journal.
func (s *Service) recordChange(ctx context.Context, who actor.Actor, target string, change api.Change) error {
	s.logger.Info("change", "action", change.Action, "target", target, "detail", change.Detail,
		"actorType", who.Type, "actor", who.Name)
	return s.state.RecordChange(context.WithoutCancel(ctx), state.Change{
		At: s.now(), Actor: who, Action: string(change.Action), Target: target, Detail: change.Detail,
	})
}

// recordEvent shows an event in service status and logs it. repository is
// empty for an event about no repository.
func (s *Service) recordEvent(kind state.EventKind, repository, message string) {
	switch kind {
	case state.EventError:
		s.logger.Error(message, "repository", repository)
	case state.EventPrivacy:
		s.logger.Warn(message, "kind", kind, "repository", repository)
	default:
		s.logger.Info(message, "kind", kind, "repository", repository)
	}
	err := s.state.RecordEvent(context.Background(), state.Event{At: s.now(), Kind: kind, Repository: repository, Message: message})
	if err != nil {
		s.logger.Error("could not record an event", "error", err)
	}
}
