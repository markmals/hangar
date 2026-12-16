package state

import (
	"testing"
)

func key(name, fingerprint string) Key {
	return Key{
		Name:        name,
		Type:        "ssh-ed25519",
		Fingerprint: fingerprint,
		Comment:     name + "@mac",
		Line:        "ssh-ed25519 AAAA" + fingerprint,
		AddedAt:     t0,
		AddedBy:     orion,
	}
}

func TestKeyNamesAndFingerprintsAreUnique(t *testing.T) {
	store := openStore(t)
	if err := store.AddKey(ctx, key("mark-mac", "SHA256:one")); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	if err := store.AddKey(ctx, key("mark-mac", "SHA256:two")); err == nil {
		t.Fatal("a second key with the same name was added")
	}
	if err := store.AddKey(ctx, key("agent", "SHA256:one")); err == nil {
		t.Fatal("the same key was added under a second name")
	}
}

func TestKeysAreFoundByNameAndFingerprint(t *testing.T) {
	store := openStore(t)
	want := key("mark-mac", "SHA256:one")
	store.AddKey(ctx, want)

	byName, found, err := store.KeyByName(ctx, "mark-mac")
	if err != nil || !found || byName != want {
		t.Fatalf("KeyByName = %+v, %v, %v", byName, found, err)
	}
	byFingerprint, found, err := store.KeyByFingerprint(ctx, "SHA256:one")
	if err != nil || !found || byFingerprint != want {
		t.Fatalf("KeyByFingerprint = %+v, %v, %v", byFingerprint, found, err)
	}
	if _, found, _ := store.KeyByFingerprint(ctx, "SHA256:other"); found {
		t.Fatal("an unknown fingerprint was found")
	}
}

func TestKeysPageByName(t *testing.T) {
	store := openStore(t)
	for _, name := range []string{"c", "a", "b"} {
		store.AddKey(ctx, key(name, "SHA256:"+name))
	}
	first, err := store.Keys(ctx, "", 2)
	if err != nil || len(first) != 2 || first[0].Name != "a" || first[1].Name != "b" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	rest, err := store.Keys(ctx, "b", 2)
	if err != nil || len(rest) != 1 || rest[0].Name != "c" {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
}

func TestRemovedKeyIsGone(t *testing.T) {
	store := openStore(t)
	store.AddKey(ctx, key("mark-mac", "SHA256:one"))

	removed, err := store.RemoveKey(ctx, "mark-mac")
	if err != nil || !removed {
		t.Fatalf("RemoveKey = %v, %v", removed, err)
	}
	if _, found, _ := store.KeyByFingerprint(ctx, "SHA256:one"); found {
		t.Fatal("the removed key is still found")
	}
	if removed, _ := store.RemoveKey(ctx, "mark-mac"); removed {
		t.Fatal("removing a missing key reported a removal")
	}
}
