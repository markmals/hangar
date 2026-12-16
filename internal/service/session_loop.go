package service

import (
	"context"
	"errors"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

// startSession starts the repository's session loop, serving opened first
// when it is not nil. The loop takes over the pending offers and waiting
// runners of predecessor, the stopped loop it replaces, when there is one.
func (s *Service) startSession(record state.Repository, opened github.Session, predecessor *sessionLoop) error {
	ctx, cancel := context.WithCancel(s.base)
	loop := &sessionLoop{
		repository: record.FullName,
		scaleSetID: record.ScaleSetID,
		cancel:     cancel,
		done:       make(chan struct{}),
		state:      api.BackingOff,
		since:      s.now(),
	}
	if predecessor != nil {
		loop.pending.inherit(&predecessor.pending)
		loop.toStart, predecessor.toStart = predecessor.toStart, nil
	}
	if err := s.sessions.add(loop); err != nil {
		cancel()
		if opened != nil {
			s.closeSession(ctx, record.FullName, opened)
		}
		s.abandon(loop)
		return err
	}
	go s.runSession(ctx, loop, opened)
	return nil
}

// stopSession stops the repository's loop, if it has one, waits until it has
// closed its session, and returns it, for a loop that replaces it to take
// over or for abandon. It returns nil when there was no loop.
func (s *Service) stopSession(repository string) *sessionLoop {
	loop := s.sessions.remove(repository)
	if loop == nil {
		return nil
	}
	loop.cancel()
	<-loop.done
	return loop
}

func (s *Service) runSession(ctx context.Context, loop *sessionLoop, session github.Session) {
	defer close(loop.done)
	backoff := s.firstBackoff
	for {
		if session == nil {
			opened, err := s.scaleSets.OpenSession(ctx, loop.repository, loop.scaleSetID, s.owner)
			if err != nil {
				if ctx.Err() != nil || !s.backOff(ctx, loop, err, &backoff) {
					return
				}
				continue
			}
			session = opened
		}
		loop.connected(session.Statistics(), s.now())
		backoff = s.firstBackoff
		err := s.serveSession(ctx, loop, session)
		s.closeSession(ctx, loop.repository, session)
		session = nil
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errNotPrivate):
			s.goBackground(func(ctx context.Context) { s.disableNonPrivate(ctx, loop.repository) })
			return
		}
		if !s.backOff(ctx, loop, err, &backoff) {
			return
		}
	}
}

// backOff records the failure and waits before the next attempt, doubling
// the wait up to maxBackoff. It reports false when ctx ended first.
func (s *Service) backOff(ctx context.Context, loop *sessionLoop, err error, backoff *time.Duration) bool {
	loop.failed(err, s.now())
	s.logger.Warn("message session failed", "repository", loop.repository, "retryIn", backoff.String(), "error", err)
	timer := time.NewTimer(*backoff)
	defer timer.Stop()
	*backoff = min(*backoff*2, s.maxBackoff)
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Service) closeSession(ctx context.Context, repository string, session github.Session) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCloseTimeout)
	defer cancel()
	if err := session.Close(closeCtx); err != nil {
		s.logger.Warn("could not close the message session", "repository", repository, "error", err)
	}
}

// serveSession polls the session and handles each message, acknowledging it
// once handled, until the session fails or ctx ends. Before each poll, which
// a change in the free capacity interrupts, it starts the runners it has
// waiting and acquires the offers it still has pending. Ending ctx interrupts
// a poll but not work on a job, so a stopped loop never leaves a job
// half-acquired or half-started.
func (s *Service) serveSession(ctx context.Context, loop *sessionLoop, session github.Session) error {
	work := context.WithoutCancel(ctx)
	lastMessageID := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.startQueued(work, loop); err != nil {
			return err
		}
		if err := s.acquirePending(work, loop, session); err != nil {
			return err
		}
		pollCtx, interrupt := context.WithCancel(ctx)
		capacity, end := s.slots.beginPoll(interrupt)
		message, err := session.GetMessage(pollCtx, lastMessageID, capacity)
		end()
		interrupted := pollCtx.Err() != nil
		interrupt()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil && interrupted:
			continue
		case err != nil:
			return err
		case message == nil:
			continue
		}
		if err := s.handleMessage(work, loop, session, message); err != nil {
			return err
		}
		if err := session.DeleteMessage(work, message.MessageID); err != nil {
			return err
		}
		lastMessageID = message.MessageID
	}
}
