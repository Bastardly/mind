package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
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
	match := strings.Join(terms, " OR ")
	rows, err := s.r.QueryContext(ctx, discoverySQL, project, match, match, id, id, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var out strings.Builder
	out.WriteString("Possible matches only. Verify context, versions and outcome with get_context before recommending.\n")
	const omitted = "More matches omitted by limit or budget.\n"
	count := 0
	for rows.Next() {
		var source, name, pid, title, kind, status, field, snippet, answer string
		if err := rows.Scan(&source, &name, &pid, &title, &kind, &status, &field, &snippet, &answer); err != nil {
			return "", err
		}
		line := fmt.Sprintf("- %s (%s) | %s (%s, %s, %s)\n  %s: %s\n", name, source, title, pid, kind, status, field, snippet)
		if answer != "" {
			line += "  Recorded answer: " + answer + "\n"
		}
		if count == 3 || out.Len()+len(line)+len(omitted) > int(budget)*3 {
			out.WriteString(omitted)
			break
		}
		out.WriteString(line)
		count++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if count == 0 && !strings.HasSuffix(out.String(), omitted) {
		return "No matching posts in other projects. Try alternate terms or an error code.", nil
	}
	return out.String(), nil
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
			if seen[word] || commonWords[word] || len(word) > 128 || utf8.RuneCountInString(word) < 2 {
				continue
			}
			switch word {
			case "a", "an", "is", "of", "to", "in", "on", "or", "at", "by", "it", "we", "my", "as", "be", "do", "the", "and", "for", "how", "can", "are", "was", "our", "not":
				continue
			}
			seen[word] = true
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
		ORDER BY a.activity_at DESC, a.id LIMIT 1), '')
FROM ranked r JOIN posts p ON p.id = r.id JOIN foreign_posts f ON f.post_id = p.id
JOIN subjects s ON s.id = f.project
WHERE r.position = 1 AND p.status IN ('active','resolved','answered') AND p.id != ?
	AND NOT EXISTS (SELECT 1 FROM links WHERE (src_id = ? AND dst_id = p.id) OR (dst_id = ? AND src_id = p.id))
ORDER BY r.score, p.status IN ('resolved','answered') DESC, p.activity_at DESC, p.id LIMIT 4`
