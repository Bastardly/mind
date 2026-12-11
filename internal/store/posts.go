package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"mind/internal/model"
)

type CreatePostInput struct {
	Kind         string   `json:"kind"`
	Title        string   `json:"title"`
	Body         string   `json:"body,omitempty"`
	Why          string   `json:"why,omitempty"`
	Status       string   `json:"status,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Subjects     []string `json:"subjects"` // subject ids, or exact subject names/aliases
	PostedAsUser bool     `json:"posted_as_user,omitempty"`
	Verbatim     bool     `json:"verbatim,omitempty"`
	// OriginProject: the project the writer's session is working in. Dropped if it isn't a project.
	OriginProject string `json:"origin_project,omitempty"`
}

// WriteResult is returned by writes that may carry soft warnings.
type WriteResult struct {
	Post     model.Post      `json:"post"`
	Warnings []string        `json:"warnings,omitempty"`
	Similar  []model.Similar `json:"similar,omitempty"`
}

const postCols = "id, kind, title, body, why, status, reason, author_id, posted_as_user, verbatim, version, created_at, updated_at, activity_at"

// postSelect is postCols plus the read-only origin, for SELECTs that go through scanPost.
const postSelect = postCols + ", COALESCE(origin_project, '')"

func scanPost(sc interface{ Scan(...any) error }) (model.Post, error) {
	var p model.Post
	var c, u, a int64
	err := sc.Scan(&p.ID, &p.Kind, &p.Title, &p.Body, &p.Why, &p.Status, &p.Reason, &p.AuthorID, &p.PostedAsUser, &p.Verbatim, &p.Version, &c, &u, &a, &p.OriginProject)
	p.CreatedAt, p.UpdatedAt, p.ActivityAt = fromMS(c), fromMS(u), fromMS(a)
	return p, err
}

// originProject returns id if it names a project subject, else "". A wrong or stale origin must
// never block a write, so it is dropped rather than refused.
func originProject(ctx context.Context, q querier, id string) string {
	if id == "" {
		return ""
	}
	var kind string
	if err := q.QueryRowContext(ctx, `SELECT kind FROM subjects WHERE id = ?`, id).Scan(&kind); err != nil || kind != model.SubjectProject {
		return ""
	}
	return id
}

// WordLimits returns the soft and hard word limits for a comment or a post of the given kind.
// Posts written by the human user get the (larger) user limits.
func (s *Store) WordLimits(what, kind string, human bool) (soft, hard int) {
	soft, hard = s.limits.PostSoft, s.limits.PostHard
	switch {
	case what == "comment":
		return s.limits.CommentSoft, s.limits.CommentHard
	case kind == model.KindSummary:
		soft, hard = s.limits.SummarySoft, s.limits.SummaryHard
	}
	if human {
		soft, hard = max(soft, s.limits.UserPostSoft), max(hard, s.limits.UserPostHard)
	}
	return soft, hard
}

// checkWords enforces soft/hard word limits. It returns warnings for soft overruns.
func (s *Store) checkWords(what, kind, text string, human bool) ([]string, error) {
	soft, hard := s.WordLimits(what, kind, human)
	n := wordCount(text)
	if hard > 0 && n > hard {
		return nil, &Error{Code: CodeTooLong, Message: fmt.Sprintf("%s is %d words; the limit is %d (aim for %d). Shorten it, or split extra detail into journal comments.", what, n, hard, soft),
			Details: map[string]int{"words": n, "soft": soft, "hard": hard}}
	}
	if soft > 0 && n > soft {
		return []string{fmt.Sprintf("%s is %d words; please aim for %d or fewer", what, n, soft)}, nil
	}
	return nil, nil
}

func validKind(k string) bool   { return model.Contains(model.PostKinds, k) }
func validStatus(s string) bool { return model.Contains(model.PostStatuses, s) }

func errExternal() error {
	return errf(CodeForbidden, "only the user can write external posts or change a post's kind to or from external; mention an outside fact in a comment, or ask the user to record it")
}

func needsWhy(kind string) bool { return kind == model.KindDecision || kind == model.KindConclusion }
func needsReason(status string) bool {
	return status == model.StatusRejected || status == model.StatusSuperseded
}

// resolveSubjects maps ids or exact names/aliases to subject ids.
func (s *Store) resolveSubjects(ctx context.Context, q querier, refs []string) ([]string, error) {
	var out []string
	for _, r := range dedupe(refs) {
		var id string
		var err error
		if model.TypeOf(r) == model.TypeSubject {
			err = q.QueryRowContext(ctx, `SELECT id FROM subjects WHERE id = ?`, r).Scan(&id)
		} else {
			n := normalize(r)
			err = q.QueryRowContext(ctx, `SELECT id FROM subjects WHERE norm = ? UNION ALL SELECT subject_id FROM subject_aliases WHERE norm = ? LIMIT 1`, n, n).Scan(&id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			e := errf(CodeNotFound, "unknown subject %q: use match_subjects to find it, or create it first", r)
			if cands, _ := s.MatchSubjects(ctx, r, 3); len(cands) > 0 {
				e.Details = map[string]any{"candidates": cands}
			}
			return nil, e
		}
		if err != nil {
			return nil, err
		}
		if !model.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *Store) CreatePost(ctx context.Context, by model.Author, in CreatePostInput) (WriteResult, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
	in.Why = strings.TrimSpace(in.Why)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Status == "" {
		in.Status = model.StatusActive
	}
	switch {
	case !validKind(in.Kind):
		return WriteResult{}, errf(CodeInvalid, "kind must be one of %s (use add_comment for anything else)", strings.Join(model.PostKinds, ", "))
	case in.Title == "":
		return WriteResult{}, errf(CodeInvalid, "title is required")
	case len([]rune(in.Title)) > 140:
		return WriteResult{}, errf(CodeInvalid, "title must be 140 characters or fewer")
	case needsWhy(in.Kind) && in.Why == "":
		return WriteResult{}, errf(CodeInvalid, "a %s needs a why", in.Kind)
	case !validStatus(in.Status):
		return WriteResult{}, errf(CodeInvalid, "status must be one of %s", strings.Join(model.PostStatuses, ", "))
	case needsReason(in.Status) && in.Reason == "":
		return WriteResult{}, errf(CodeInvalid, "status %s needs a reason", in.Status)
	case len(in.Subjects) == 0:
		return WriteResult{}, errf(CodeInvalid, "a post needs at least one subject")
	}
	if !by.IsHuman && (in.PostedAsUser || in.Verbatim) {
		return WriteResult{}, errf(CodeInvalid, "agents always write as themselves; posted_as_user and verbatim are only set by the user's own token. Say in the text that it is the user's idea instead")
	}
	if !by.IsHuman && in.Kind == model.KindExternal {
		return WriteResult{}, errExternal()
	}
	warnings, err := s.checkWords("post", in.Kind, in.Title+" "+in.Body, by.IsHuman)
	if err != nil {
		return WriteResult{}, err
	}
	now := s.now().UTC()
	p := model.Post{ID: newID("p_"), Kind: in.Kind, Title: in.Title, Body: in.Body, Why: in.Why, Status: in.Status, Reason: in.Reason,
		AuthorID: by.ID, PostedAsUser: in.PostedAsUser || by.IsHuman, Verbatim: in.Verbatim || by.IsHuman, Version: 1,
		CreatedAt: now, UpdatedAt: now, ActivityAt: now}
	var subjectIDs []string
	err = s.tx(ctx, func(tx *sql.Tx) error {
		subjectIDs, err = s.resolveSubjects(ctx, tx, in.Subjects)
		if err != nil {
			return err
		}
		p.OriginProject = originProject(ctx, tx, in.OriginProject)
		if _, err := tx.ExecContext(ctx, `INSERT INTO posts (`+postCols+`, origin_project) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?, ''))`,
			p.ID, p.Kind, p.Title, p.Body, p.Why, p.Status, p.Reason, p.AuthorID, b2i(p.PostedAsUser), b2i(p.Verbatim), p.Version, ms(now), ms(now), ms(now), p.OriginProject); err != nil {
			return err
		}
		for _, sid := range subjectIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO post_subjects (post_id, subject_id) VALUES (?, ?)`, p.ID, sid); err != nil {
				return err
			}
		}
		if err := insertRevision(ctx, tx, p, by.ID, now); err != nil {
			return err
		}
		return s.bump(ctx, tx, p.ID, now)
	})
	if err != nil {
		return WriteResult{}, err
	}
	similar, err := s.similarPosts(ctx, p.ID, p.Title+" "+p.Body, subjectIDs)
	if err != nil {
		return WriteResult{}, err
	}
	p, err = s.GetPost(ctx, p.ID)
	return WriteResult{Post: p, Warnings: warnings, Similar: similar}, err
}

func insertRevision(ctx context.Context, q querier, p model.Post, editor string, at time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT INTO revisions (post_id, version, kind, title, body, why, status, reason, editor_id, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Version, p.Kind, p.Title, p.Body, p.Why, p.Status, p.Reason, editor, ms(at))
	return err
}

// bump marks a post and its subjects as recently active. Only writes call this.
func (s *Store) bump(ctx context.Context, q querier, postID string, at time.Time) error {
	if _, err := q.ExecContext(ctx, `UPDATE posts SET activity_at = ? WHERE id = ?`, ms(at), postID); err != nil {
		return err
	}
	// The post's subjects and all their ancestors (so a project lights up when its sub-subjects do).
	_, err := q.ExecContext(ctx, `WITH RECURSIVE up(id) AS (
			SELECT subject_id FROM post_subjects WHERE post_id = ?
			UNION SELECT l.dst_id FROM links l JOIN up ON l.src_id = up.id WHERE l.rel = 'part_of')
		UPDATE subjects SET activity_at = ? WHERE id IN (SELECT id FROM up)`, postID, ms(at))
	return err
}

func getPost(ctx context.Context, q querier, id string) (model.Post, error) {
	p, err := scanPost(q.QueryRowContext(ctx, `SELECT `+postSelect+` FROM posts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, notFound("post", id)
	}
	return p, err
}

func (s *Store) GetPost(ctx context.Context, id string) (model.Post, error) {
	p, err := getPost(ctx, s.r, id)
	if err != nil {
		return p, err
	}
	list := []model.Post{p}
	err = s.fillPosts(ctx, list)
	return list[0], err
}

func (s *Store) fillPosts(ctx context.Context, list []model.Post) error {
	if len(list) == 0 {
		return nil
	}
	idx := map[string]int{}
	ids := make([]string, len(list))
	for i := range list {
		idx[list[i].ID] = i
		ids[i] = list[i].ID
		list[i].Subjects = []model.Ref{}
	}
	rows, err := s.r.QueryContext(ctx, `SELECT ps.post_id, s.id, s.name FROM post_subjects ps JOIN subjects s ON s.id = ps.subject_id
		WHERE ps.post_id IN (`+placeholders(len(ids))+`) ORDER BY s.name`, anys(ids)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		var r model.Ref
		if err := rows.Scan(&pid, &r.ID, &r.Title); err != nil {
			return err
		}
		list[idx[pid]].Subjects = append(list[idx[pid]].Subjects, r)
	}
	return rows.Err()
}

type PostFilter struct {
	Kind     string
	Status   string // exact status, or "live" for active/parked/answered
	AuthorID string
	Subject  string // posts attached directly to this subject
	Under    string // posts on this subject or any of its sub-subjects (part_of, recursively)
	Since    time.Time
	Limit    int
}

func (s *Store) ListPosts(ctx context.Context, f PostFilter) ([]model.Post, error) {
	q := `SELECT ` + postSelect + ` FROM posts WHERE 1=1`
	args := []any{}
	q, args = postFilterSQL(q, args, f, "")
	q += ` ORDER BY activity_at DESC LIMIT ?`
	args = append(args, limitOr(f.Limit, 100))
	return s.queryPosts(ctx, q, args...)
}

func limitOr(n, def int) int {
	if n <= 0 {
		return def
	}
	return min(n, 1000)
}

func postFilterSQL(q string, args []any, f PostFilter, alias string) (string, []any) {
	col := func(c string) string {
		if alias == "" {
			return c
		}
		return alias + "." + c
	}
	if f.Kind != "" {
		q += ` AND ` + col("kind") + ` = ?`
		args = append(args, f.Kind)
	}
	switch f.Status {
	case "":
	case "live":
		q += ` AND ` + col("status") + ` IN ('active', 'parked', 'answered', 'resolved')`
	default:
		q += ` AND ` + col("status") + ` = ?`
		args = append(args, f.Status)
	}
	if f.AuthorID != "" {
		q += ` AND ` + col("author_id") + ` = ?`
		args = append(args, f.AuthorID)
	}
	if f.Subject != "" {
		q += ` AND ` + col("id") + ` IN (SELECT post_id FROM post_subjects WHERE subject_id = ?)`
		args = append(args, f.Subject)
	}
	if f.Under != "" {
		q += ` AND ` + col("id") + ` IN (SELECT post_id FROM post_subjects WHERE subject_id IN (
			WITH RECURSIVE down(id) AS (SELECT ? UNION SELECT l.src_id FROM links l JOIN down ON l.dst_id = down.id WHERE l.rel = 'part_of')
			SELECT id FROM down))`
		args = append(args, f.Under)
	}
	if !f.Since.IsZero() {
		q += ` AND ` + col("activity_at") + ` >= ?`
		args = append(args, ms(f.Since))
	}
	return q, args
}

func (s *Store) queryPosts(ctx context.Context, q string, args ...any) ([]model.Post, error) {
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := []model.Post{}
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.fillPosts(ctx, out)
}

type UpdatePostInput struct {
	Version        int      `json:"version"`
	Kind           *string  `json:"kind,omitempty"`
	Title          *string  `json:"title,omitempty"`
	Body           *string  `json:"body,omitempty"`
	Why            *string  `json:"why,omitempty"`
	Status         *string  `json:"status,omitempty"`
	Reason         *string  `json:"reason,omitempty"`
	PostedAsUser   *bool    `json:"posted_as_user,omitempty"`
	Verbatim       *bool    `json:"verbatim,omitempty"`
	AddSubjects    []string `json:"add_subjects,omitempty"`
	RemoveSubjects []string `json:"remove_subjects,omitempty"`
}

func (s *Store) UpdatePost(ctx context.Context, by model.Author, id string, in UpdatePostInput) (WriteResult, error) {
	var warnings []string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPost(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Version != p.Version {
			cur, _ := s.GetPost(ctx, id)
			return &Error{Code: CodeVersion, Message: fmt.Sprintf("post %s is at version %d, not %d; re-read it and apply your change again", id, p.Version, in.Version), Details: cur}
		}
		old := p
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = strings.TrimSpace(*v)
			}
		}
		set(&p.Kind, in.Kind)
		set(&p.Title, in.Title)
		set(&p.Body, in.Body)
		set(&p.Why, in.Why)
		set(&p.Status, in.Status)
		set(&p.Reason, in.Reason)
		if !by.IsHuman && ((in.PostedAsUser != nil && *in.PostedAsUser) || (in.Verbatim != nil && *in.Verbatim)) {
			return errf(CodeInvalid, "agents always write as themselves; posted_as_user and verbatim are only set by the user's own token. Say in the text that it is the user's idea instead")
		}
		if !by.IsHuman && p.Kind != old.Kind && (p.Kind == model.KindExternal || old.Kind == model.KindExternal) {
			return errExternal()
		}
		if in.PostedAsUser != nil {
			p.PostedAsUser = *in.PostedAsUser
		}
		if in.Verbatim != nil {
			p.Verbatim = *in.Verbatim
		}
		statusChanged := p.Status != old.Status
		switch {
		case !validKind(p.Kind):
			return errf(CodeInvalid, "kind must be one of %s", strings.Join(model.PostKinds, ", "))
		case p.Title == "":
			return errf(CodeInvalid, "title cannot be empty")
		case needsWhy(p.Kind) && p.Why == "":
			return errf(CodeInvalid, "a %s needs a why", p.Kind)
		case !validStatus(p.Status):
			return errf(CodeInvalid, "status must be one of %s", strings.Join(model.PostStatuses, ", "))
		case statusChanged && needsReason(p.Status) && (in.Reason == nil || p.Reason == ""):
			return errf(CodeInvalid, "changing status to %s needs a reason", p.Status)
		}
		if statusChanged && !needsReason(p.Status) && in.Reason == nil {
			p.Reason = ""
		}
		if p.Title != old.Title || p.Body != old.Body || p.Kind != old.Kind {
			// The limit follows who wrote the post, not who is editing it.
			var human bool
			if err := tx.QueryRowContext(ctx, `SELECT is_human FROM authors WHERE id = ?`, old.AuthorID).Scan(&human); err != nil {
				return err
			}
			w, err := s.checkWords("post", p.Kind, p.Title+" "+p.Body, human)
			if err != nil {
				return err
			}
			warnings = w
		}

		subjectsChanged := false
		if len(in.AddSubjects) > 0 {
			ids, err := s.resolveSubjects(ctx, tx, in.AddSubjects)
			if err != nil {
				return err
			}
			for _, sid := range ids {
				res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO post_subjects (post_id, subject_id) VALUES (?, ?)`, id, sid)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n > 0 {
					subjectsChanged = true
				}
			}
		}
		for _, sid := range in.RemoveSubjects {
			res, err := tx.ExecContext(ctx, `DELETE FROM post_subjects WHERE post_id = ? AND subject_id = ?`, id, sid)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				subjectsChanged = true
			}
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM post_subjects WHERE post_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errf(CodeInvalid, "a post needs at least one subject")
		}

		contentChanged := p.Kind != old.Kind || p.Title != old.Title || p.Body != old.Body || p.Why != old.Why ||
			p.Status != old.Status || p.Reason != old.Reason || p.PostedAsUser != old.PostedAsUser || p.Verbatim != old.Verbatim
		if !contentChanged && !subjectsChanged {
			return nil
		}
		now := s.now().UTC()
		if contentChanged {
			if err := s.savePost(ctx, tx, &p, by.ID, now); err != nil {
				return err
			}
		}
		if statusChanged {
			if err := s.statusComment(ctx, tx, by, p, old.Status, now); err != nil {
				return err
			}
		}
		return s.bump(ctx, tx, id, now)
	})
	if err != nil {
		return WriteResult{}, err
	}
	p, err := s.GetPost(ctx, id)
	return WriteResult{Post: p, Warnings: warnings}, err
}

// savePost writes p with a bumped version and records a revision.
func (s *Store) savePost(ctx context.Context, tx *sql.Tx, p *model.Post, editor string, now time.Time) error {
	p.Version++
	p.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `UPDATE posts SET kind=?, title=?, body=?, why=?, status=?, reason=?, posted_as_user=?, verbatim=?, version=?, updated_at=? WHERE id=?`,
		p.Kind, p.Title, p.Body, p.Why, p.Status, p.Reason, b2i(p.PostedAsUser), b2i(p.Verbatim), p.Version, ms(now), p.ID); err != nil {
		return err
	}
	return insertRevision(ctx, tx, *p, editor, now)
}

// statusComment records a status change in the post's journal.
func (s *Store) statusComment(ctx context.Context, tx *sql.Tx, by model.Author, p model.Post, from string, now time.Time) error {
	body := fmt.Sprintf("Status: %s → %s.", from, p.Status)
	if p.Reason != "" {
		body += " Reason: " + p.Reason
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO comments (id, post_id, author_id, posted_as_user, body, created_at) VALUES (?,?,?,?,?,?)`,
		newID("c_"), p.ID, by.ID, b2i(by.IsHuman), body, ms(now))
	return err
}

// setStatus changes a post's status as a side effect of a link (supersedes/answers).
func (s *Store) setStatus(ctx context.Context, tx *sql.Tx, by model.Author, postID, status, reason string, now time.Time) error {
	p, err := getPost(ctx, tx, postID)
	if err != nil {
		return err
	}
	if p.Status == status {
		return nil
	}
	from := p.Status
	p.Status, p.Reason = status, reason
	if err := s.savePost(ctx, tx, &p, by.ID, now); err != nil {
		return err
	}
	if err := s.statusComment(ctx, tx, by, p, from, now); err != nil {
		return err
	}
	return s.bump(ctx, tx, postID, now)
}

func (s *Store) DeletePost(ctx context.Context, by model.Author, id string) error {
	if !by.IsHuman {
		return errf(CodeForbidden, "only the user can delete posts; agents should set status archived or rejected instead")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE src_id = ? OR dst_id = ?`, id, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM posts WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return notFound("post", id)
		}
		return nil
	})
}

func (s *Store) Revisions(ctx context.Context, postID string) ([]model.Revision, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT post_id, version, kind, title, body, why, status, reason, editor_id, created_at FROM revisions WHERE post_id = ? ORDER BY version DESC`, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Revision{}
	for rows.Next() {
		var r model.Revision
		var at int64
		if err := rows.Scan(&r.PostID, &r.Version, &r.Kind, &r.Title, &r.Body, &r.Why, &r.Status, &r.Reason, &r.EditorID, &at); err != nil {
			return nil, err
		}
		r.CreatedAt = fromMS(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// similarPosts finds live posts sharing a subject whose wording overlaps text.
func (s *Store) similarPosts(ctx context.Context, selfID, text string, subjectIDs []string) ([]model.Similar, error) {
	words := significantWords(text)
	if len(words) == 0 || len(subjectIDs) == 0 {
		return nil, nil
	}
	terms := make([]string, 0, len(words))
	for w := range words {
		terms = append(terms, `"`+w+`"`)
	}
	sort.Strings(terms)
	args := []any{strings.Join(terms, " OR "), selfID}
	args = append(args, anys(subjectIDs)...)
	rows, err := s.r.QueryContext(ctx, `SELECT p.id, p.title, p.body, p.kind, p.status FROM posts_fts f JOIN posts p ON p.rowid = f.rowid
		WHERE posts_fts MATCH ? AND p.id != ? AND p.status IN ('active', 'parked', 'answered', 'resolved')
		AND p.id IN (SELECT post_id FROM post_subjects WHERE subject_id IN (`+placeholders(len(subjectIDs))+`))
		ORDER BY bm25(posts_fts) LIMIT 25`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Similar
	for rows.Next() {
		var sm model.Similar
		var body string
		if err := rows.Scan(&sm.ID, &sm.Title, &body, &sm.Kind, &sm.Status); err != nil {
			return nil, err
		}
		sm.Score = round2(overlap(words, significantWords(sm.Title+" "+body)))
		if sm.Score >= 0.3 {
			out = append(out, sm)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 3 {
		out = out[:3]
	}
	return out, rows.Err()
}

var commonWords = map[string]bool{"this": true, "that": true, "with": true, "from": true, "have": true, "will": true, "should": true,
	"would": true, "could": true, "about": true, "into": true, "they": true, "them": true, "their": true, "there": true, "what": true,
	"when": true, "which": true, "were": true, "been": true, "also": true, "more": true, "some": true, "than": true, "then": true,
	"just": true, "like": true, "make": true, "only": true, "very": true, "your": true, "user": true, "want": true, "need": true}

func significantWords(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(normalize(text)) {
		if len(w) < 4 || commonWords[w] {
			continue
		}
		out[singularWord(w)] = true
	}
	return out
}

// overlap is the share of the smaller word set found in the larger one.
func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	small, big := a, b
	if len(small) > len(big) {
		small, big = big, small
	}
	n := 0
	for w := range small {
		if big[w] {
			n++
		}
	}
	// Penalise very lopsided sizes so a 3-word post isn't "similar" to every long one.
	ratio := float64(len(small)) / float64(len(big))
	return float64(n) / float64(len(small)) * (0.5 + 0.5*ratio)
}
