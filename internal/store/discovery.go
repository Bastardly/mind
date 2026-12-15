package store

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"mind/internal/model"
)

// DiscoverRelated retrieves evidence, not semantic judgments. The caller can
// supply alternative terms to bridge different technologies or languages.
func (s *Store) DiscoverRelated(ctx context.Context, project, id, query string, budget ContextBudget) (string, error) {
	if project == "" {
		return "", errf(CodeInvalid, "call orient with a project before discovery")
	}
	scope, err := s.GetSubject(ctx, project)
	if err != nil {
		return "", err
	}
	if scope.Kind != model.SubjectProject {
		return "", errf(CodeInvalid, "discovery requires a project")
	}
	var journal []model.Comment
	if id != "" {
		p, err := s.GetPost(ctx, id)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(query) == "" {
			journal, err = s.Comments(ctx, id, 0)
			if err != nil {
				return "", err
			}
		}
		query += " " + p.Title + " " + p.Body + " " + p.Why
	}
	terms := discoveryTerms(query, journal)
	if len(terms) == 0 {
		return "", errf(CodeInvalid, "provide a post id or searchable terms in q")
	}
	if budget == 0 {
		budget = 1000
	}
	limit := discoveryLimit(budget)
	match := strings.Join(terms, " OR ")
	rows, err := s.r.QueryContext(ctx, discoverySQL, project, match, match, id, id, id, discoveryPool)
	if err != nil {
		return "", err
	}
	var leads []discoveryLead
	for rows.Next() {
		var l discoveryLead
		if err := rows.Scan(&l.source, &l.name, &l.id, &l.title, &l.kind, &l.status, &l.field, &l.snippet, &l.answer, &l.bm25, &l.activity); err != nil {
			rows.Close()
			return "", err
		}
		leads = append(leads, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(leads) == 0 {
		return "No matching posts in other projects. Try alternate terms or an error code.", nil
	}
	if err := s.matchedTerms(ctx, terms, leads); err != nil {
		return "", err
	}
	rankLeads(leads, s.now())

	var out strings.Builder
	out.WriteString("Possible matches only. Verify context, versions and outcome with get_context before recommending.\n")
	const omitted = "More matches omitted by limit or budget. A larger budget shows more.\n"
	for i, l := range leads {
		shown := l.matched
		if len(shown) > 6 {
			shown = append(shown[:6:6], "…")
		}
		line := fmt.Sprintf("- %s (%s) | %s (%s, %s, %s)\n  Matched %d/%d: %s\n  %s: %s\n",
			l.name, l.source, l.title, l.id, l.kind, l.status, len(l.matched), len(terms), strings.Join(shown, ", "), l.field, l.snippet)
		if l.answer != "" {
			line += "  Recorded answer: " + l.answer + "\n"
		}
		if i == limit || out.Len()+len(line)+len(omitted) > int(budget)*3 {
			out.WriteString(omitted)
			break
		}
		out.WriteString(line)
	}
	if id != "" {
		fmt.Fprintf(&out, "Record useful findings as one comment on %s, citing each source project and post ID as plain text.\n", id)
	} else {
		out.WriteString("Record useful findings as one comment on the post you are working on. If none fits, report them to the user instead of guessing.\n")
	}
	return out.String(), nil
}

// discoveryPool is how many BM25 candidates are re-ranked in Go.
const discoveryPool = 60

// discoveryLimit scales the number of leads with the budget: 3 at brief,
// 10 at standard, 25 at deep and above.
func discoveryLimit(budget ContextBudget) int {
	return max(3, min(25, int(budget)/400))
}

type discoveryLead struct {
	source, name, id, title, kind, status, field, snippet, answer string
	bm25                                                          float64
	activity                                                      int64
	matched                                                       []string
	score                                                         float64
}

// matchedTerms records which query terms each lead matches in its post or
// journal, using the same stemming FTS tokenizer as the search itself.
func (s *Store) matchedTerms(ctx context.Context, terms []string, leads []discoveryLead) error {
	index := map[string]int{}
	for i, l := range leads {
		index[l.id] = i
	}
	for _, term := range terms {
		rows, err := s.r.QueryContext(ctx, `
			SELECT p.id FROM posts_fts JOIN posts p ON p.rowid = posts_fts.rowid WHERE posts_fts MATCH ?
			UNION
			SELECT c.post_id FROM comments_fts JOIN comments c ON c.rowid = comments_fts.rowid WHERE comments_fts MATCH ?`, term, term)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pid string
			if err := rows.Scan(&pid); err != nil {
				rows.Close()
				return err
			}
			if i, ok := index[pid]; ok {
				leads[i].matched = append(leads[i].matched, strings.Trim(term, `"`))
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// rankLeads blends keyword relevance, recency and outcome into one score.
// Relevance is the BM25 score times the share of query terms matched, each
// relative to the best candidate, so one shared rare word can't outrank a post
// that shares most of the problem's words. Age decays the score with a 180-day
// half-life down to a floor of 50%, so an old fix stays findable. Resolved and
// answered posts, the ones with a known outcome, get a 25% boost.
func rankLeads(leads []discoveryLead, now time.Time) {
	best, most := 0.0, 0
	for _, l := range leads {
		best = math.Max(best, -l.bm25)
		most = max(most, len(l.matched))
	}
	for i := range leads {
		l := &leads[i]
		keyword, coverage := 1.0, 1.0
		if best > 0 {
			keyword = -l.bm25 / best
		}
		if most > 0 {
			coverage = float64(len(l.matched)) / float64(most)
		}
		days := math.Max(0, now.Sub(time.UnixMilli(l.activity)).Hours()/24)
		recency := 0.5 + 0.5*math.Pow(0.5, days/180)
		outcome := 1.0
		if l.status == "resolved" || l.status == "answered" {
			outcome = 1.25
		}
		l.score = keyword * coverage * recency * outcome
	}
	sort.SliceStable(leads, func(i, j int) bool {
		if leads[i].score != leads[j].score {
			return leads[i].score > leads[j].score
		}
		return leads[i].id < leads[j].id
	})
}

func discoveryTerms(query string, journal []model.Comment) []string {
	const limit = 24
	seen := map[string]bool{}
	var terms []string
	add := func(text string, stop int) {
		for _, word := range strings.Fields(normalize(text)) {
			if len(terms) >= stop {
				break
			}
			// The FTS tokenizer stems, so "day" and "days" are one term.
			key := singularWord(word)
			if seen[key] || commonWords[word] || len(word) > 128 || utf8.RuneCountInString(word) < 2 {
				continue
			}
			if discoveryStopWords[word] {
				continue
			}
			seen[key] = true
			terms = append(terms, `"`+word+`"`)
		}
	}
	if len(journal) == 0 {
		add(query, limit)
		return terms
	}
	anchor := significantWords(query)
	type entry struct {
		body  string
		score float64
	}
	var selected []entry
	// Comments are oldest first. Keep the latest substantive note first,
	// then prefer overlap with the seed, breaking ties by recency.
	for i := len(journal) - 1; i >= 0; i-- {
		body := journal[i].Body
		if strings.HasPrefix(body, "Status: ") && strings.Contains(body, " → ") {
			_, body, _ = strings.Cut(body, "Reason: ")
		}
		words := significantWords(body)
		if len(words) < 2 {
			continue
		}
		score := overlap(anchor, words)
		if len(selected) == 0 || score > 0 {
			selected = append(selected, entry{body, score})
		}
	}
	if len(selected) > 1 {
		older := selected[1:]
		sort.SliceStable(older, func(i, j int) bool { return older[i].score > older[j].score })
	}
	selected = selected[:min(3, len(selected))]
	// Reserve up to four new terms per note, returning unused slots to the seed.
	add(query, limit-4*len(selected))
	for _, note := range selected {
		add(note.body, len(terms)+4)
	}
	if len(terms) < limit {
		add(query, limit)
	}
	return terms
}

// discoveryStopWords are English function words. They match nearly every post,
// so they would only crowd out the words that describe the problem.
var discoveryStopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an the and or but nor so if else then than as at by for from in into of off on onto out over to up
		with without about after before again also any all both each few more most other some such no not only own same too very
		is are was were be been being am do does did done has have had having can could will would shall should may might must
		it its it's this that these those there here what which who whom whose when where why how
		i me my we us our you your he him his she her they them their one ones get gets got make makes made use uses used
		just now new still even yet via per like case cases way thing things etc ie eg
		because since while until though although whether never always often maybe
		go goes going went two three four five six seven eight nine ten first second third once twice`) {
		m[w] = true
	}
	return m
}()

// Resolve membership before limiting. Materialize FTS snippets before window
// functions so SQLite evaluates them while the matching row is still current.
const discoverySQL = `
WITH RECURSIVE membership(subject, project) AS (
	SELECT id, id FROM subjects WHERE kind = 'project'
	UNION
	SELECT l.src_id, m.project FROM membership m JOIN links l ON l.dst_id = m.subject WHERE l.rel = 'part_of'
), foreign_posts AS (
	SELECT ps.post_id, min(m.project) AS project
	FROM post_subjects ps JOIN membership m ON m.subject = ps.subject_id
	GROUP BY ps.post_id HAVING max(m.project = ?) = 0
), hits AS MATERIALIZED (
	SELECT p.id, 'Post' AS field, snippet(posts_fts, -1, '«', '»', '…', 22) AS excerpt,
		bm25(posts_fts) AS score, p.id AS hit
	FROM posts_fts JOIN posts p ON p.rowid = posts_fts.rowid WHERE posts_fts MATCH ?
	UNION ALL
	SELECT c.post_id, 'Journal', snippet(comments_fts, 0, '«', '»', '…', 22),
		bm25(comments_fts), c.id
	FROM comments_fts JOIN comments c ON c.rowid = comments_fts.rowid WHERE comments_fts MATCH ?
), ranked AS (
	SELECT *, row_number() OVER (PARTITION BY id ORDER BY score, hit) AS position FROM hits
)
SELECT s.id, substr(s.name,1,60), p.id, substr(p.title,1,100), p.kind, p.status,
	r.field, substr(r.excerpt,1,180),
	coalesce((SELECT a.id || ' ' || substr(a.title,1,70) FROM links l JOIN posts a ON a.id = l.src_id
		WHERE l.dst_id = p.id AND l.rel = 'answers' AND a.status IN ('active','resolved','answered')
		ORDER BY a.activity_at DESC, a.id LIMIT 1), ''),
	r.score, p.activity_at
FROM ranked r JOIN posts p ON p.id = r.id JOIN foreign_posts f ON f.post_id = p.id
JOIN subjects s ON s.id = f.project
WHERE r.position = 1 AND p.status IN ('active','resolved','answered') AND p.id != ?
	AND NOT EXISTS (SELECT 1 FROM links WHERE (src_id = ? AND dst_id = p.id) OR (dst_id = ? AND src_id = p.id))
ORDER BY r.score, p.id LIMIT ?`
