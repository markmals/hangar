package state

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/actor"
)

var (
	ctx     = context.Background()
	t0      = time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	orion   = actor.Actor{Type: actor.UnixUser, Name: "orion"}
	markMac = actor.Actor{Type: actor.SSHKey, Name: "mark-mac"}
)

func openStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "hangar.sqlite3"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestReopeningKeepsEverythingWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hangar.sqlite3")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	repo := Repository{FullName: "markmals/ref", ScaleSetID: 41, Enrollment: Enabled, EnabledAt: t0, Actor: markMac}
	if err := store.PutRepository(ctx, repo); err != nil {
		t.Fatalf("PutRepository: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, found, err := reopened.Repository(ctx, "markmals/ref")
	if err != nil || !found {
		t.Fatalf("Repository after reopen = %v, %v", found, err)
	}
	if got != repo {
		t.Fatalf("Repository after reopen = %+v, want %+v", got, repo)
	}
}

func TestOpenRefusesAPathItCannotCreate(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "missing", "hangar.sqlite3")); err == nil {
		t.Fatal("Open in a missing directory succeeded")
	}
}

func TestChangesKeepTheirActorInOrder(t *testing.T) {
	store := openStore(t)
	first := Change{At: t0, Actor: markMac, Action: "set-variable", Target: "markmals/ref", Detail: "set LINUX_RUNNER=tangerine"}
	second := Change{At: t0.Add(time.Second), Actor: orion, Action: "add-key", Target: "mark-mac", Detail: "authorize mark-mac"}
	for _, change := range []Change{first, second} {
		if err := store.RecordChange(ctx, change); err != nil {
			t.Fatalf("RecordChange: %v", err)
		}
	}
	got, err := store.Changes(ctx)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(got) != 2 || got[0] != first || got[1] != second {
		t.Fatalf("Changes = %+v", got)
	}
}

func TestRecentEventsAreNewestFirstAndBounded(t *testing.T) {
	store := openStore(t)
	for i := range 5 {
		event := Event{At: t0.Add(time.Duration(i) * time.Minute), Kind: EventError, Message: string(rune('a' + i))}
		if i == 3 {
			event = Event{At: event.At, Kind: EventPrivacy, Repository: "markmals/ref", Message: "public"}
		}
		if err := store.RecordEvent(ctx, event); err != nil {
			t.Fatalf("RecordEvent: %v", err)
		}
	}
	got, err := store.RecentEvents(ctx, 3)
	if err != nil {
		t.Fatalf("RecentEvents: %v", err)
	}
	want := []Event{
		{At: t0.Add(4 * time.Minute), Kind: EventError, Message: "e"},
		{At: t0.Add(3 * time.Minute), Kind: EventPrivacy, Repository: "markmals/ref", Message: "public"},
		{At: t0.Add(2 * time.Minute), Kind: EventError, Message: "c"},
	}
	if len(got) != len(want) {
		t.Fatalf("RecentEvents = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("RecentEvents[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
