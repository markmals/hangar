package cli

import (
	"context"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/markmals/hangar"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/registry"
)

// document is one shipped Markdown file.
type document struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Content string `json:"content"`
	// paragraphs are the body's blocks, for excerpts; fields weight its
	// title, headings and body for search.
	paragraphs []string
	fields     []registry.Field
}

type documentHit struct {
	Path    string  `json:"path"`
	Title   string  `json:"title"`
	Excerpt string  `json:"excerpt"`
	Score   float64 `json:"score"`
}

type documentResults struct {
	Items      []documentHit `json:"items"`
	HasMore    bool          `json:"hasMore"`
	NextCursor *string       `json:"nextCursor"`
}

// documents are the shipped Markdown files, by path. A directory's README.md
// describes the directory's conventions rather than hangar, so it is not one.
var documents = sync.OnceValue(func() []document {
	var docs []document
	_ = fs.WalkDir(hangar.Docs, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || (path.Base(p) == "README.md" && path.Dir(p) != ".") {
			return err
		}
		content, err := hangar.Docs.ReadFile(p)
		if err != nil {
			return err
		}
		docs = append(docs, newDocument(p, string(content)))
		return nil
	})
	return docs
})

func newDocument(p, content string) document {
	frontmatter, body := splitFrontmatter(content)
	doc := document{Path: p, Title: p, Content: content}
	var headings []string
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		doc.paragraphs = append(doc.paragraphs, block)
		if heading, ok := strings.CutPrefix(block, "#"); ok {
			headings = append(headings, strings.TrimLeft(heading, "# "))
		}
	}
	if len(headings) > 0 {
		doc.Title = headings[0]
	}
	for _, line := range strings.Split(frontmatter, "\n") {
		if title, ok := strings.CutPrefix(line, "title:"); ok {
			doc.Title = strings.Trim(strings.TrimSpace(title), `"'`)
		}
	}
	doc.fields = []registry.Field{
		registry.NewField(1.0, doc.Title),
		registry.NewField(0.8, strings.Join(headings, "\n")),
		registry.NewField(0.6, body),
	}
	return doc
}

func splitFrontmatter(content string) (frontmatter, body string) {
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return "", content
	}
	frontmatter, body, ok = strings.Cut(rest, "\n---\n")
	if !ok {
		return "", content
	}
	return frontmatter, body
}

func docsSearch(_ context.Context, _ *app, in registry.Invocation) (any, error) {
	return searchDocuments(in.Arg("topic"), in.Int("limit")), nil
}

func searchDocuments(topic string, limit int) documentResults {
	terms := registry.Terms(topic)
	var hits []documentHit
	for _, doc := range documents() {
		if score := registry.Score(terms, doc.fields); score > 0 {
			hits = append(hits, documentHit{Path: doc.Path, Title: doc.Title, Excerpt: excerpt(doc, terms), Score: score})
		}
	}
	slices.SortStableFunc(hits, func(a, b documentHit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		default:
			return 0
		}
	})
	results := documentResults{Items: hits[:min(len(hits), limit)], HasMore: len(hits) > limit}
	for i := range results.Items {
		results.Items[i].Score = math.Round(results.Items[i].Score*100) / 100
	}
	if results.Items == nil {
		results.Items = []documentHit{}
	}
	return results
}

// excerptBytes bounds an excerpt's length.
const excerptBytes = 240

// excerpt is the passage of the paragraph matching the most terms, from the
// start of the sentence of its first match. Prose beats a heading or a table
// that matches as many terms, and a code block is the last resort.
func excerpt(doc document, terms []string) string {
	best, bestCount, bestKind := "", 0, 0
	for _, paragraph := range doc.paragraphs {
		count, kind := matches(paragraph, terms), kindOf(paragraph)
		if better(count, kind, bestCount, bestKind) {
			best, bestCount, bestKind = paragraph, count, kind
		}
	}
	words := strings.Fields(best)
	first := max(0, slices.IndexFunc(words, func(w string) bool { return matches(w, terms) > 0 }))
	start := first
	for start > 0 && first-start < 25 && !strings.HasSuffix(words[start-1], ".") {
		start--
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	end := start
	for ; end < len(words) && b.Len()+len(words[end]) < excerptBytes; end++ {
		if end > start {
			b.WriteString(" ")
		}
		b.WriteString(words[end])
	}
	if end < len(words) {
		b.WriteString("…")
	}
	return b.String()
}

func better(count, kind, bestCount, bestKind int) bool {
	switch {
	case count == 0:
		return false
	case bestCount == 0:
		return true
	case (kind == 0) != (bestKind == 0):
		return kind > 0
	case count != bestCount:
		return count > bestCount
	default:
		return kind > bestKind
	}
}

// kindOf ranks a paragraph as an excerpt: prose 2, a heading or table 1, a
// code block 0.
func kindOf(paragraph string) int {
	switch {
	case strings.HasPrefix(paragraph, "```"):
		return 0
	case strings.HasPrefix(paragraph, "#"), strings.HasPrefix(paragraph, "|"):
		return 1
	default:
		return 2
	}
}

func matches(text string, terms []string) int {
	count := 0
	present := registry.Terms(text)
	for _, term := range slices.Compact(slices.Sorted(slices.Values(terms))) {
		if slices.Contains(present, term) {
			count++
		}
	}
	return count
}

func docsShow(_ context.Context, _ *app, in registry.Invocation) (any, error) {
	wanted := strings.TrimPrefix(path.Clean(in.Arg("path")), "./")
	for _, doc := range documents() {
		if doc.Path == wanted {
			return doc, nil
		}
	}
	failed := failure.New(failure.NotFound, "no shipped document %q", wanted).With("path", wanted)
	for _, hit := range searchDocuments(strings.NewReplacer("/", " ", ".md", "", "-", " ").Replace(wanted), 3).Items {
		failed.Suggest("hangar docs show " + hit.Path)
	}
	return nil, failed.Suggest(`hangar docs search "<topic>"`)
}
