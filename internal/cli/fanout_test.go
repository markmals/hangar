package cli

import (
	"encoding/json"
	"maps"
	"testing"

	"pgregory.net/rapid"

	"github.com/markmals/hangar/internal/hosts"
)

func TestCursorResumesEveryHostAtItsOwnCursor(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cursors := rapid.MapOfN(rapid.StringMatching(`[a-z][a-z0-9-]{0,10}`), rapid.String(), 1, 5).Draw(t, "cursors")
		var targets []hosts.Host
		for name := range cursors {
			targets = append(targets, hosts.Host{Name: name})
		}
		got, err := decodeCursor(encodeCursor(cursors), targets)
		if err != nil || !maps.Equal(got, cursors) {
			t.Fatalf("decoded %v, %v; want %v", got, err, cursors)
		}
	})
}

func TestLabelingKeepsEveryFieldAndAddsTheHost(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		object := rapid.MapOf(rapid.StringMatching(`[a-z]{1,8}`), rapid.String()).Draw(t, "object")
		delete(object, "host")
		host := rapid.StringMatching(`[a-z][a-z0-9-]{0,10}`).Draw(t, "host")
		raw, _ := json.Marshal(object)
		out, err := labeled(raw, host)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%s is not JSON: %v", out, err)
		}
		object["host"] = host
		if !maps.Equal(got, object) {
			t.Fatalf("labeled %s = %s", raw, out)
		}
	})
}
