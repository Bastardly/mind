package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"mind/internal/model"
)

type SearchHit struct {
	Type    string    `json:"type"` // post | comment | subject
	ID      string    `json:"id"`
	PostID  string    `json:"post_id,omitempty"`
	Title   string    `json:"title"`
	Kind    string    `json:"kind,omitempty"`
	Status  string    `json:"status,omitempty"`
	Snippet string    `json:"snippet,omitempty"`
	At      time.Time `json:"at"`
}

// ftsQuery turns free text into a safe FTS5 query: every word must match (prefix match on the last).
func ftsQuery(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = `"` + w + `"`
		if i == len(words)-1 {
			words[i] += "*"
		}
	}
	return strings.Join(words, " ")
}

// Search runs full-text search over posts and comments, and name search over subjects.
func (s *Store) Search(ctx context.Context, text string, f PostFilter) ([]SearchHit, error) {
	q := ftsQuery(text)
	limit := limitOr(f.Limit, 30)
	hits := []SearchHit{}
	if q == "" {
		posts, err := s.ListPosts(ctx, f)
		for _, p := range posts {
			hits = append(hits, SearchHit{Type: model.TypePost, ID: p.ID, PostID: p.ID, Title: p.Title, Kind: p.Kind, Status: p.Status, Snippet: oneLine(p.Body, 160), At: p.ActivityAt})
		}
		return hits, err
	}

	if f.Kind == "" && f.Status == "" && f.AuthorID == "" && f.Subject == "" {
		subs, err := s.ListSubjects(ctx, SubjectFilter{Q: text, Limit: 5})
		if err != nil {
			return nil, err
		}
		for _, sj := range subs {
			hits = append(hits, SearchHit{Type: model.TypeSubject, ID: sj.ID, Title: sj.Name, Kind: sj.Kind, Snippet: oneLine(sj.Description, 160), At: sj.ActivityAt})
		}
	}

	pq := `SELECT p.id, p.title, p.kind, p.status, snippet(posts_fts, -1, '«', '»', '…', 16), p.activity_at
		FROM posts_fts JOIN posts p ON p.rowid = posts_fts.rowid WHERE posts_fts MATCH ?`
	args := []any{q}
	pq, args = postFilterSQL(pq, args, f, "p")
	pq += ` ORDER BY bm25(posts_fts) LIMIT ?`
	args = append(args, limit)
	rows, err := s.r.QueryContext(ctx, pq, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h SearchHit
		var at int64
		if err := rows.Scan(&h.ID, &h.Title, &h.Kind, &h.Status, &h.Snippet, &at); err != nil {
			rows.Close()
			return nil, err
		}
		h.Type, h.PostID, h.At = model.TypePost, h.ID, fromMS(at)
		hits = append(hits, h)
	}
	rows.Close()

	cq := `SELECT c.id, c.post_id, p.title, p.kind, p.status, snippet(comments_fts, 0, '«', '»', '…', 16), c.created_at
		FROM comments_fts JOIN comments c ON c.rowid = comments_fts.rowid JOIN posts p ON p.id = c.post_id WHERE comments_fts MATCH ?`
	cargs := []any{q}
	cf := f
	cf.AuthorID = "" // author filter applies to the comment's author below
	cq, cargs = postFilterSQL(cq, cargs, cf, "p")
	if f.AuthorID != "" {
		cq += ` AND c.author_id = ?`
		cargs = append(cargs, f.AuthorID)
	}
	cq += ` ORDER BY bm25(comments_fts) LIMIT ?`
	cargs = append(cargs, limit)
	rows, err = s.r.QueryContext(ctx, cq, cargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h SearchHit
		var at int64
		if err := rows.Scan(&h.ID, &h.PostID, &h.Title, &h.Kind, &h.Status, &h.Snippet, &at); err != nil {
			return nil, err
		}
		h.Type, h.At = model.TypeComment, fromMS(at)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

type ActivityItem struct {
	At       time.Time `json:"at"`
	Type     string    `json:"type"`   // post | comment | subject | link
	Action   string    `json:"action"` // created | edited | status | commented | linked
	ID       string    `json:"id"`
	PostID   string    `json:"post_id,omitempty"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	AuthorID string    `json:"author_id"`
	Flagged  bool      `json:"flagged,omitempty"`
}

// Activity lists writes since a time, newest first.
type ActivityFilters struct {
	HiddenAuthors []string `json:"hiddenAuthors"`
	Targets       []string `json:"targets"` // nil means unrestricted; [] matches nothing.
}

func (s *Store) Activity(ctx context.Context, since time.Time, limit int, filters ActivityFilters) ([]ActivityItem, error) {
	limit = limitOr(limit, 200)
	args := []any{ms(since), ms(since), ms(since), ms(since)}
	where := ""
	if len(filters.HiddenAuthors) > 0 {
		authors, err := json.Marshal(filters.HiddenAuthors)
		if err != nil {
			return nil, err
		}
		where += " AND author_id NOT IN (SELECT value FROM json_each(?))"
		args = append(args, string(authors))
	}
	if filters.Targets != nil {
		targets, err := json.Marshal(filters.Targets)
		if err != nil {
			return nil, err
		}
		where += " AND COALESCE(NULLIF(post_id, ''), id) IN (SELECT value FROM json_each(?))"
		args = append(args, string(targets))
	}
	rows, err := s.r.QueryContext(ctx, `
		SELECT * FROM (
			SELECT r.created_at AS at, 'post' AS type,
				CASE WHEN r.version = 1 THEN 'created'
				     WHEN r.status != COALESCE((SELECT status FROM revisions r2 WHERE r2.post_id = r.post_id AND r2.version = r.version - 1), r.status) THEN 'status'
				     ELSE 'edited' END AS action,
				r.post_id AS id, r.post_id AS post_id, r.title AS title, r.kind || ' · ' || r.status AS detail, r.editor_id AS author_id, 0 AS flagged
			FROM revisions r WHERE r.created_at >= ?
			UNION ALL
			SELECT c.created_at, 'comment', 'commented', c.id, c.post_id, p.title, substr(c.body, 1, 200), c.author_id, 0
			FROM comments c JOIN posts p ON p.id = c.post_id WHERE c.created_at >= ?
			UNION ALL
			SELECT created_at, 'subject', 'created', id, '', name, kind, created_by, flagged_distinct FROM subjects WHERE created_at >= ?
			UNION ALL
			SELECT created_at, 'link', 'linked', src_id, CASE WHEN src_type = 'post' THEN src_id ELSE '' END, src_id || ' ' || rel || ' ' || dst_id, rel, created_by, 0
			FROM links WHERE created_at >= ?
		) WHERE 1=1`+where+` ORDER BY at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityItem{}
	for rows.Next() {
		var a ActivityItem
		var at int64
		if err := rows.Scan(&at, &a.Type, &a.Action, &a.ID, &a.PostID, &a.Title, &a.Detail, &a.AuthorID, &a.Flagged); err != nil {
			return nil, err
		}
		a.At = fromMS(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

type GraphNode struct {
	ID           string    `json:"id"`
	Type         string    `json:"type"` // subject | post
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	Status       string    `json:"status,omitempty"`
	AuthorID     string    `json:"author_id"`
	PostedAsUser bool      `json:"posted_as_user,omitempty"`
	Verbatim     bool      `json:"verbatim,omitempty"`
	ActivityAt   time.Time `json:"activity_at"`
	CreatedAt    time.Time `json:"created_at"`
	Comments     int       `json:"comments,omitempty"`
	Flagged      bool      `json:"flagged,omitempty"`
}

type GraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Rel    string `json:"rel"` // about | part_of | relates_to | refines | ...
}

type Graph struct {
	Pins    map[string][]string `json:"pins,omitempty"`
	Focus   []Focus             `json:"focus,omitempty"`
	Nodes   []GraphNode         `json:"nodes"`
	Edges   []GraphEdge         `json:"edges"`
	Authors []model.Author      `json:"authors"`
}

func (s *Store) Graph(ctx context.Context) (Graph, error) {
	g := Graph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	var err error
	if g.Focus, err = s.focus(ctx, ""); err != nil {
		return g, err
	}
	if g.Pins, err = s.pinScopes(ctx); err != nil {
		return g, err
	}
	if g.Authors, err = s.ListAuthors(ctx); err != nil {
		return g, err
	}
	rows, err := s.r.QueryContext(ctx, `SELECT id, kind, name, created_by, activity_at, created_at, flagged_distinct FROM subjects`)
	if err != nil {
		return g, err
	}
	for rows.Next() {
		n := GraphNode{Type: model.TypeSubject}
		var a, c int64
		rows.Scan(&n.ID, &n.Kind, &n.Title, &n.AuthorID, &a, &c, &n.Flagged)
		n.ActivityAt, n.CreatedAt = fromMS(a), fromMS(c)
		g.Nodes = append(g.Nodes, n)
	}
	rows.Close()
	rows, err = s.r.QueryContext(ctx, `SELECT id, kind, title, status, author_id, posted_as_user, verbatim, activity_at, created_at,
		(SELECT COUNT(*) FROM comments c WHERE c.post_id = posts.id) FROM posts`)
	if err != nil {
		return g, err
	}
	for rows.Next() {
		n := GraphNode{Type: model.TypePost}
		var a, c int64
		rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Status, &n.AuthorID, &n.PostedAsUser, &n.Verbatim, &a, &c, &n.Comments)
		n.ActivityAt, n.CreatedAt = fromMS(a), fromMS(c)
		g.Nodes = append(g.Nodes, n)
	}
	rows.Close()
	rows, err = s.r.QueryContext(ctx, `SELECT post_id, subject_id FROM post_subjects`)
	if err != nil {
		return g, err
	}
	for rows.Next() {
		e := GraphEdge{Rel: "about"}
		rows.Scan(&e.Source, &e.Target)
		g.Edges = append(g.Edges, e)
	}
	rows.Close()
	links, err := s.AllLinks(ctx)
	for _, l := range links {
		g.Edges = append(g.Edges, GraphEdge{Source: l.SrcID, Target: l.DstID, Rel: l.Rel})
	}
	return g, err
}
