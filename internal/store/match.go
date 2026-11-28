package store

import (
	"context"
	"sort"
	"strings"
	"unicode"

	"mind/internal/model"
)

// Thresholds for subject matching.
const (
	// StrongMatch blocks subject creation unless the caller lists the candidate in distinct_from.
	StrongMatch = 0.8
	// minCandidate is the lowest score worth showing.
	minCandidate = 0.3
)

// normalize lowercases, strips punctuation and collapses whitespace.
func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		case !space && b.Len() > 0:
			b.WriteRune(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// singular applies naive English singularisation to each word.
func singular(norm string) string {
	words := strings.Fields(norm)
	for i, w := range words {
		words[i] = singularWord(w)
	}
	return strings.Join(words, " ")
}

func singularWord(w string) string {
	switch {
	case len(w) <= 3:
		return w
	case strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "sses"), strings.HasSuffix(w, "shes"), strings.HasSuffix(w, "ches"), strings.HasSuffix(w, "xes"), strings.HasSuffix(w, "zes"):
		return w[:len(w)-2]
	case strings.HasSuffix(w, "ss"), strings.HasSuffix(w, "us"), strings.HasSuffix(w, "is"):
		return w
	case strings.HasSuffix(w, "s"):
		return w[:len(w)-1]
	}
	return w
}

func trigrams(s string) map[string]bool {
	s = "  " + s + " "
	r := []rune(s)
	out := map[string]bool{}
	for i := 0; i+3 <= len(r); i++ {
		out[string(r[i:i+3])] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

var stopwords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "for": true, "in": true, "on": true, "to": true}

func contentWords(norm string) []string {
	var out []string
	for _, w := range strings.Fields(norm) {
		if !stopwords[w] {
			out = append(out, w)
		}
	}
	return out
}

// scoreName compares a query against one name/alias. Both must be normalized.
func scoreName(q, name string) (float64, string) {
	if q == name {
		return 1, "exact"
	}
	sq, sn := singular(q), singular(name)
	if sq == sn {
		return 0.95, "plural form"
	}
	best, why := jaccard(trigrams(sq), trigrams(sn)), "similar spelling"
	if d := levenshtein(sq, sn); d > 0 {
		longest := max(len([]rune(sq)), len([]rune(sn)))
		ratio := 1 - float64(d)/float64(longest)
		// A typo or two in a reasonably long name is a strong match.
		if d <= 2 && longest >= 6 && ratio > best {
			best, why = max(ratio, StrongMatch), "likely typo"
		} else if ratio > best {
			best = ratio
		}
	}
	// One name's words contained in the other's: related, but not the same thing.
	qw, nw := contentWords(sq), contentWords(sn)
	if len(qw) > 0 && len(nw) > 0 && len(qw) != len(nw) {
		small, big := qw, nw
		if len(small) > len(big) {
			small, big = big, small
		}
		all := true
		for _, w := range small {
			if !model.Contains(big, w) {
				all = false
				break
			}
		}
		if all && best < 0.6 {
			best, why = 0.6, "contains the same words"
		}
	}
	return best, why
}

// MatchSubjects returns the top candidates for name, best first. It always returns the best
// few (above a low floor) so the agent can make the semantic call itself.
func (s *Store) MatchSubjects(ctx context.Context, name string, limit int) ([]model.Candidate, error) {
	q := normalize(name)
	if q == "" {
		return nil, errf(CodeInvalid, "name is required")
	}
	if limit <= 0 {
		limit = 5
	}
	rows, err := s.r.QueryContext(ctx, `
		SELECT id, name, name FROM subjects
		UNION ALL
		SELECT s.id, s.name, a.alias FROM subject_aliases a JOIN subjects s ON s.id = a.subject_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := map[string]model.Candidate{}
	for rows.Next() {
		var id, subj, matched string
		if err := rows.Scan(&id, &subj, &matched); err != nil {
			return nil, err
		}
		score, why := scoreName(q, normalize(matched))
		if matched != subj && why == "exact" {
			why = "alias"
		}
		if score < minCandidate {
			continue
		}
		if cur, ok := best[id]; !ok || score > cur.Score {
			best[id] = model.Candidate{ID: id, Name: subj, Matched: matched, Score: round2(score), Why: why}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]model.Candidate, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }
