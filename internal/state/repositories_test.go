package state

import (
	"testing"
)

func TestRepositoriesAreListedByFullNameAndUpdatedInPlace(t *testing.T) {
	store := openStore(t)
	for _, repo := range []Repository{
		{FullName: "markmals/trove", ScaleSetID: 7, Enrollment: Enabled, EnabledAt: t0, Actor: orion},
		{FullName: "markmals/ref", ScaleSetID: 41, Enrollment: Enabled, EnabledAt: t0, Actor: markMac},
	} {
		if err := store.PutRepository(ctx, repo); err != nil {
			t.Fatalf("PutRepository: %v", err)
		}
	}
	draining := Repository{FullName: "markmals/ref", ScaleSetID: 41, Enrollment: Draining, EnabledAt: t0, Actor: orion}
	if err := store.PutRepository(ctx, draining); err != nil {
		t.Fatalf("PutRepository update: %v", err)
	}

	got, err := store.Repositories(ctx)
	if err != nil {
		t.Fatalf("Repositories: %v", err)
	}
	if len(got) != 2 || got[0] != draining || got[1].FullName != "markmals/trove" {
		t.Fatalf("Repositories = %+v", got)
	}
}

func TestDeletedRepositoryIsGone(t *testing.T) {
	store := openStore(t)
	repo := Repository{FullName: "markmals/ref", ScaleSetID: 41, Enrollment: Enabled, EnabledAt: t0, Actor: orion}
	if err := store.PutRepository(ctx, repo); err != nil {
		t.Fatalf("PutRepository: %v", err)
	}
	if err := store.DeleteRepository(ctx, "markmals/ref"); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}
	if _, found, err := store.Repository(ctx, "markmals/ref"); err != nil || found {
		t.Fatalf("Repository after delete = %v, %v", found, err)
	}
}
