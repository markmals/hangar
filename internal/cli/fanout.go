package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
)

// pageItems is a fanout read of pages: every host's items, labeled.
type pageItems struct {
	Items       []json.RawMessage `json:"items"`
	HasMore     bool              `json:"hasMore"`
	NextCursor  *string           `json:"nextCursor"`
	Partial     bool              `json:"partial"`
	Unreachable []unreachableHost `json:"unreachable"`
}

// objectItems is a fanout read of one object per host, labeled.
type objectItems struct {
	Items       []json.RawMessage `json:"items"`
	Partial     bool              `json:"partial"`
	Unreachable []unreachableHost `json:"unreachable"`
}

// pageCall reads one page from a host, resuming at its cursor when it has one.
type pageCall func(ctx context.Context, client *api.ClientWithResponses, limit int, cursor *string) (response, error)

func (a *app) readTargets(in registry.Invocation) ([]hosts.Host, error) {
	known, err := a.known()
	if err != nil {
		return nil, err
	}
	return hosts.ForRead(known, in.String("host"), a.env.Getenv("HANGAR_HOST"))
}

// readPages asks every target for a page. A --cursor resumes only the hosts
// it names, each at its own cursor.
func (a *app) readPages(ctx context.Context, in registry.Invocation, read pageCall) (any, error) {
	targets, cursors, err := a.pageTargets(in)
	if err != nil {
		return nil, err
	}
	answers := a.fanout(ctx, targets, func(ctx context.Context, client *api.ClientWithResponses, h hosts.Host) (response, error) {
		var cursor *string
		if c, ok := cursors[h.Name]; ok {
			cursor = &c
		}
		return read(ctx, client, in.Int("limit"), cursor)
	})
	out := pageItems{Items: []json.RawMessage{}, Unreachable: []unreachableHost{}}
	next := map[string]string{}
	for _, ans := range answers {
		p, failed := pageOf(ans)
		if failed == nil {
			failed = appendLabeled(&out.Items, p.Items, ans.host.Name)
		}
		if failed != nil {
			out.Unreachable = append(out.Unreachable, unreachableHost{ans.host.Name, failed})
		} else if p.HasMore && p.NextCursor != nil {
			next[ans.host.Name] = *p.NextCursor
		}
	}
	if len(answers) > 0 && len(out.Unreachable) == len(answers) {
		return nil, noneAnswered(out.Unreachable)
	}
	out.Partial = len(out.Unreachable) > 0
	if len(next) > 0 {
		out.HasMore, out.NextCursor = true, new(encodeCursor(next))
	}
	return out, nil
}

// pageTargets are the hosts a page read asks, with the cursor each resumes at.
func (a *app) pageTargets(in registry.Invocation) ([]hosts.Host, map[string]string, error) {
	targets, err := a.readTargets(in)
	if err != nil || !in.Changed("cursor") {
		return targets, map[string]string{}, err
	}
	cursors, err := decodeCursor(in.String("cursor"), targets)
	if err != nil {
		return nil, nil, err
	}
	return slices.DeleteFunc(targets, func(h hosts.Host) bool { _, ok := cursors[h.Name]; return !ok }), cursors, nil
}

type page struct {
	Items      []json.RawMessage `json:"items"`
	HasMore    bool              `json:"hasMore"`
	NextCursor *string           `json:"nextCursor"`
}

func pageOf(ans hostAnswer) (page, *failure.Error) {
	var p page
	if ans.err != nil {
		return p, ans.err
	}
	if err := json.Unmarshal(ans.raw, &p); err != nil {
		return p, failure.New(failure.Internal, "%s answered with a malformed page: %v", ans.host.Name, err).With("host", ans.host.Name)
	}
	return p, nil
}

// readObjects asks every target for one object.
func (a *app) readObjects(ctx context.Context, in registry.Invocation, op call) (any, error) {
	targets, err := a.readTargets(in)
	if err != nil {
		return nil, err
	}
	out := objectItems{Items: []json.RawMessage{}, Unreachable: []unreachableHost{}}
	answers := a.fanout(ctx, targets, op)
	for _, ans := range answers {
		if ans.err == nil {
			ans.err = appendLabeled(&out.Items, []json.RawMessage{ans.raw}, ans.host.Name)
		}
		if ans.err != nil {
			out.Unreachable = append(out.Unreachable, unreachableHost{ans.host.Name, ans.err})
		}
	}
	if len(answers) > 0 && len(out.Unreachable) == len(answers) {
		return nil, noneAnswered(out.Unreachable)
	}
	out.Partial = len(out.Unreachable) > 0
	return out, nil
}

func appendLabeled(items *[]json.RawMessage, raw []json.RawMessage, host string) *failure.Error {
	for _, item := range raw {
		labeledItem, err := labeled(item, host)
		if err != nil {
			return failure.As(err)
		}
		*items = append(*items, labeledItem)
	}
	return nil
}

// A fanout cursor is the base64url JSON of each unfinished host's own cursor.
func encodeCursor(cursors map[string]string) string {
	raw, _ := json.Marshal(cursors)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(cursor string, targets []hosts.Host) (map[string]string, error) {
	var cursors map[string]string
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err == nil {
		err = json.Unmarshal(raw, &cursors)
	}
	if err != nil || len(cursors) == 0 {
		return nil, failure.New(failure.InvalidArgument, "--cursor is not a nextCursor this command printed").
			With("flag", "cursor").
			Suggest("Run the command again without --cursor")
	}
	for host := range cursors {
		if !slices.ContainsFunc(targets, func(h hosts.Host) bool { return h.Name == host }) {
			return nil, failure.New(failure.InvalidArgument, "--cursor resumes %s, which this command does not ask", host).
				With("flag", "cursor").With("host", host).
				Suggest("Run the command again without --cursor, or with the --host it had")
		}
	}
	return cursors, nil
}
