package store

import (
	"context"
	"database/sql"
	"strings"

	"mind/internal/model"
)

type LinkInput struct {
	Src    string `json:"src"`
	Rel    string `json:"rel"`
	Dst    string `json:"dst"`
	Reason string `json:"reason,omitempty"` // used when the link supersedes a post
}

// Link creates a typed link and applies its side effects:
//   - supersedes: dst becomes superseded (reason defaults to "Superseded by <src>")
//   - answers: dst becomes answered (a question) or resolved (an issue)
func (s *Store) Link(ctx context.Context, by model.Author, in LinkInput) (model.Link, error) {
	var l model.Link
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.addLink(ctx, tx, by, in.Src, in.Rel, in.Dst); err != nil {
			return err
		}
		now := s.now().UTC()
		switch in.Rel {
		case model.RelSupersedes:
			src, err := getPost(ctx, tx, in.Src)
			if err != nil {
				return err
			}
			reason := strings.TrimSpace(in.Reason)
			if reason == "" {
				reason = "Superseded by " + src.ID + ": " + src.Title
			}
			if err := s.setStatus(ctx, tx, by, in.Dst, model.StatusSuperseded, reason, now); err != nil {
				return err
			}
		case model.RelAnswers:
			// answers closes a question (answered) or an issue (resolved).
			dst, err := getPost(ctx, tx, in.Dst)
			if err != nil {
				return err
			}
			status := model.StatusAnswered
			if dst.Kind == model.KindIssue {
				status = model.StatusResolved
			}
			if err := s.setStatus(ctx, tx, by, in.Dst, status, "", now); err != nil {
				return err
			}
		}
		for _, id := range []string{in.Src, in.Dst} {
			if model.TypeOf(id) == model.TypePost {
				if err := s.bump(ctx, tx, id, now); err != nil {
					return err
				}
			}
		}
		l = model.Link{SrcType: model.TypeOf(in.Src), SrcID: in.Src, Rel: in.Rel, DstType: model.TypeOf(in.Dst), DstID: in.Dst, CreatedBy: by.ID, CreatedAt: now}
		return nil
	})
	return l, err
}

// addLink validates and inserts a link without side effects. Duplicate links are a no-op.
func (s *Store) addLink(ctx context.Context, q querier, by model.Author, src, rel, dst string) error {
	st, dt := model.TypeOf(src), model.TypeOf(dst)
	allowed, ok := model.AllowedRels[st+">"+dt]
	if !ok {
		return errf(CodeInvalid, "cannot link a %s to a %s (posts link to posts, subjects to subjects; attach posts to subjects via the post's subjects)", orUnknown(st), orUnknown(dt))
	}
	if !model.Contains(allowed, rel) {
		return errf(CodeInvalid, "rel between %ss must be one of %s", st, strings.Join(allowed, ", "))
	}
	if src == dst {
		return errf(CodeInvalid, "cannot link something to itself")
	}
	table := "posts"
	if st == model.TypeSubject {
		table = "subjects"
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id IN (?, ?)`, src, dst).Scan(&n); err != nil {
		return err
	}
	if n != 2 {
		return errf(CodeNotFound, "both ends of the link must exist (%s, %s)", src, dst)
	}
	switch rel {
	case model.RelPartOf:
		up, err := ancestors(ctx, q, dst)
		if err != nil {
			return err
		}
		if up[src] {
			return errf(CodeInvalid, "that would make a part_of cycle")
		}
	case model.RelAnswers:
		var srcKind, dstKind string
		q.QueryRowContext(ctx, `SELECT kind FROM posts WHERE id = ?`, src).Scan(&srcKind)
		q.QueryRowContext(ctx, `SELECT kind FROM posts WHERE id = ?`, dst).Scan(&dstKind)
		if dstKind != model.KindQuestion && dstKind != model.KindIssue {
			return errf(CodeInvalid, "answers must point at a question or an issue (src answers dst)")
		}
		if srcKind == model.KindQuestion || srcKind == model.KindIssue {
			return errf(CodeInvalid, "a %s cannot answer a %s; answer it with a decision, conclusion or idea", srcKind, dstKind)
		}
	}
	_, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO links (src_type, src_id, rel, dst_type, dst_id, created_by, created_at) VALUES (?,?,?,?,?,?,?)`,
		st, src, rel, dt, dst, by.ID, ms(s.now()))
	return err
}

func orUnknown(t string) string {
	if t == "" {
		return "unknown id"
	}
	return t
}

func (s *Store) Unlink(ctx context.Context, src, rel, dst string) error {
	res, err := s.w.ExecContext(ctx, `DELETE FROM links WHERE src_id = ? AND rel = ? AND dst_id = ?`, src, rel, dst)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errf(CodeNotFound, "no such link")
	}
	return nil
}

// LinksOf returns all links touching id.
func (s *Store) LinksOf(ctx context.Context, id string) ([]model.Link, error) {
	return s.queryLinks(ctx, `SELECT src_type, src_id, rel, dst_type, dst_id, created_by, created_at FROM links WHERE src_id = ? OR dst_id = ? ORDER BY created_at`, id, id)
}

func (s *Store) AllLinks(ctx context.Context) ([]model.Link, error) {
	return s.queryLinks(ctx, `SELECT src_type, src_id, rel, dst_type, dst_id, created_by, created_at FROM links`)
}

func (s *Store) queryLinks(ctx context.Context, q string, args ...any) ([]model.Link, error) {
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Link{}
	for rows.Next() {
		var l model.Link
		var at int64
		if err := rows.Scan(&l.SrcType, &l.SrcID, &l.Rel, &l.DstType, &l.DstID, &l.CreatedBy, &at); err != nil {
			return nil, err
		}
		l.CreatedAt = fromMS(at)
		out = append(out, l)
	}
	return out, rows.Err()
}

// Contradiction is a contradicts link between two live posts.
type Contradiction struct {
	A model.Ref `json:"a"`
	B model.Ref `json:"b"`
}

// OpenContradictions returns contradictions where both posts are still live.
// If subjectID is set, at least one side must belong to that subject.
func (s *Store) OpenContradictions(ctx context.Context, subjectID string) ([]Contradiction, error) {
	q := `SELECT a.id, a.title, b.id, b.title FROM links l
		JOIN posts a ON a.id = l.src_id JOIN posts b ON b.id = l.dst_id
		WHERE l.rel = 'contradicts' AND a.status IN ('active','parked','answered','resolved') AND b.status IN ('active','parked','answered','resolved')`
	var args []any
	if subjectID != "" {
		q += ` AND (a.id IN (SELECT post_id FROM post_subjects WHERE subject_id = ?) OR b.id IN (SELECT post_id FROM post_subjects WHERE subject_id = ?))`
		args = append(args, subjectID, subjectID)
	}
	rows, err := s.r.QueryContext(ctx, q+` ORDER BY l.created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Contradiction{}
	for rows.Next() {
		var c Contradiction
		if err := rows.Scan(&c.A.ID, &c.A.Title, &c.B.ID, &c.B.Title); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
