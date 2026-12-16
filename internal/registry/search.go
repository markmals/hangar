package registry

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// SearchHit is one command that fits an intent.
type SearchHit struct {
	Command string   `json:"command"`
	ID      string   `json:"id"`
	Summary string   `json:"summary"`
	Runs    Location `json:"runs"`
	Mutates bool     `json:"mutates"`
	Effects string   `json:"effects"`
	Score   float64  `json:"score"`
}

// SearchResults are the best hits, bounded by a limit.
type SearchResults struct {
	Items      []SearchHit `json:"items"`
	HasMore    bool        `json:"hasMore"`
	NextCursor *string     `json:"nextCursor"`
}

// Field is one part of a searchable text, weighted by how strongly a match in
// it says the text fits.
type Field struct {
	weight float64
	terms  map[string]bool
}

// NewField weights the terms of a text.
func NewField(weight float64, text string) Field {
	terms := map[string]bool{}
	for _, term := range Terms(text) {
		terms[term] = true
	}
	return Field{weight, terms}
}

var commandFields = sync.OnceValue(func() map[string][]Field {
	fields := make(map[string][]Field, len(commands))
	for _, c := range commands {
		fields[c.ID] = []Field{
			NewField(1.0, strings.Join(c.Path(), " ")),
			NewField(0.9, strings.Join(c.Keywords, " ")),
			NewField(0.8, c.Summary),
			NewField(0.5, c.Description),
			NewField(0.5, c.Effects),
		}
	}
	return fields
})

// Search ranks the commands by how well their words cover the intent's: each
// of the intent's terms counts the weight of the strongest field it appears
// in, plus a little for each other field it appears in, up to 1. The score is
// the mean over the terms, so it lies in [0, 1].
func Search(intent string, limit int) SearchResults {
	terms := Terms(intent)
	var hits []SearchHit
	for _, c := range commands {
		score := Score(terms, commandFields()[c.ID])
		if score > 0 {
			hits = append(hits, SearchHit{
				Command: c.Usage(), ID: c.ID, Summary: c.Summary, Runs: c.Runs,
				Mutates: c.Mutates, Effects: c.Effects, Score: score,
			})
		}
	}
	slices.SortStableFunc(hits, func(a, b SearchHit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		default:
			return 0
		}
	})
	results := SearchResults{Items: hits[:min(len(hits), limit)], HasMore: len(hits) > limit}
	for i := range results.Items {
		results.Items[i].Score = math.Round(results.Items[i].Score*100) / 100
	}
	if results.Items == nil {
		results.Items = []SearchHit{}
	}
	return results
}

// Score is how well weighted fields cover the distinct terms, in [0, 1].
func Score(terms []string, fields []Field) float64 {
	terms = distinct(terms)
	if len(terms) == 0 {
		return 0
	}
	var total float64
	for _, term := range terms {
		var best float64
		var others int
		for _, f := range fields {
			if !f.terms[term] {
				continue
			}
			if best > 0 {
				others++
			}
			best = max(best, f.weight)
		}
		if best > 0 {
			total += min(1, best+0.1*float64(others))
		}
	}
	return total / float64(len(terms))
}

func distinct(terms []string) []string {
	var out []string
	for _, term := range terms {
		if !slices.Contains(out, term) {
			out = append(out, term)
		}
	}
	return out
}

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an and are as at be by can do does for from how i in into is it its
		me my of on or so that the their them then this to want was we what when where which who why will
		with you your`) {
		stopWords[w] = true
	}
}

// Terms are the searchable words of a text: lowercase, without stop words,
// with common inflections folded so "running" matches "run" and "enabled"
// matches "enable".
func Terms(text string) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '’'
	})
	var terms []string
	for _, word := range words {
		word = strings.Trim(strings.TrimSuffix(strings.TrimSuffix(word, "'s"), "’s"), "'’")
		if word != "" && !stopWords[word] {
			terms = append(terms, stem(word))
		}
	}
	return terms
}

func stem(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		w = w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "ing") && len(w) > 5:
		w = undouble(w[:len(w)-3])
	case strings.HasSuffix(w, "ed") && len(w) > 4:
		w = undouble(w[:len(w)-2])
	case len(w) > 4 && hasAnySuffix(w, "ses", "xes", "zes", "ches", "shes"):
		w = w[:len(w)-2]
	case strings.HasSuffix(w, "s") && !hasAnySuffix(w, "ss", "us", "is") && len(w) > 3:
		w = w[:len(w)-1]
	}
	if strings.HasSuffix(w, "e") && len(w) > 3 {
		w = w[:len(w)-1]
	}
	return w
}

func hasAnySuffix(w string, suffixes ...string) bool {
	return slices.ContainsFunc(suffixes, func(s string) bool { return strings.HasSuffix(w, s) })
}

// undouble drops a doubled final consonant left by a suffix: "runn" → "run".
func undouble(w string) string {
	n := len(w)
	if n >= 2 && w[n-1] == w[n-2] && !strings.ContainsRune("aeioulsz", rune(w[n-1])) {
		return w[:n-1]
	}
	return w
}
