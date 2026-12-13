package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"mind/internal/model"
)

type CreateSubjectInput struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind,omitempty"` // topic (default) | project
	Description  string   `json:"description,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
	Parents      []string `json:"parents,omitempty"`       // subject ids this is part_of
	DistinctFrom []string `json:"distinct_from,omitempty"` // candidate ids the caller has judged to be different
}

// DuplicateDetails is attached to a CodeDuplicate error.
type DuplicateDetails struct {
	Candidates []model.Candidate `json:"candidates"`
	Hint       string            `json:"hint"`
}

const subjectCols = "id, name, kind, description, created_by, created_at, activity_at, flagged_distinct"

func scanSubject(sc interface{ Scan(...any) error }) (model.Subject, error) {
	var sj model.Subject
	var created, activity int64
	err := sc.Scan(&sj.ID, &sj.Name, &sj.Kind, &sj.Description, &sj.CreatedBy, &created, &activity, &sj.FlaggedDistinct)
	sj.CreatedAt, sj.ActivityAt = fromMS(created), fromMS(activity)
	return sj, err
}

func (s *Store) CreateSubject(ctx context.Context, by model.Author, in CreateSubjectInput) (model.Subject, error) {
	in.Name = strings.TrimSpace(in.Name)
	norm := normalize(in.Name)
	if norm == "" {
		return model.Subject{}, errf(CodeInvalid, "name is required")
	}
	if in.Kind == "" {
		in.Kind = model.SubjectTopic
	}
	if in.Kind != model.SubjectTopic && in.Kind != model.SubjectProject {
		return model.Subject{}, errf(CodeInvalid, "kind must be topic or project")
	}
	cands, err := s.MatchSubjects(ctx, in.Name, 5)
	if err != nil {
		return model.Subject{}, err
	}
	var blocking []model.Candidate
	flagged := false
	for _, c := range cands {
		if c.Score < StrongMatch {
			continue
		}
		if c.Score >= 1 || !model.Contains(in.DistinctFrom, c.ID) {
			// An exact name/alias match can never be overridden: it would violate uniqueness.
			blocking = append(blocking, c)
		} else {
			flagged = true
		}
	}
	if len(blocking) > 0 {
		hint := "Use the existing subject (add an alias if the wording differs), or, if it really is different, retry with distinct_from listing these candidate ids."
		if blocking[0].Score >= 1 {
			hint = "This exact name or alias already exists; use that subject."
		}
		return model.Subject{}, &Error{Code: CodeDuplicate, Message: "similar subject already exists: " + blocking[0].Name,
			Details: DuplicateDetails{Candidates: cands, Hint: hint}}
	}

	now := s.now().UTC()
	sj := model.Subject{ID: newID("s_"), Name: in.Name, Kind: in.Kind, Description: strings.TrimSpace(in.Description),
		CreatedBy: by.ID, CreatedAt: now, ActivityAt: now, FlaggedDistinct: flagged}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO subjects (`+subjectCols+`, norm) VALUES (?,?,?,?,?,?,?,?,?)`,
			sj.ID, sj.Name, sj.Kind, sj.Description, sj.CreatedBy, ms(now), ms(now), b2i(flagged), norm); err != nil {
			return err
		}
		if err := s.addAliases(ctx, tx, sj.ID, in.Aliases); err != nil {
			return err
		}
		for _, p := range dedupe(in.Parents) {
			if err := s.addLink(ctx, tx, by, sj.ID, model.RelPartOf, p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return model.Subject{}, err
	}
	return s.GetSubject(ctx, sj.ID)
}

func (s *Store) addAliases(ctx context.Context, q querier, subjectID string, aliases []string) error {
	for _, a := range dedupe(aliases) {
		n := normalize(a)
		if n == "" {
			continue
		}
		var owner string
		err := q.QueryRowContext(ctx, `SELECT id FROM subjects WHERE norm = ? UNION ALL SELECT subject_id FROM subject_aliases WHERE norm = ?`, n, n).Scan(&owner)
		if err == nil {
			if owner == subjectID {
				continue
			}
			return errf(CodeConflict, "alias %q already belongs to subject %s", a, owner)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO subject_aliases (norm, alias, subject_id) VALUES (?,?,?)`, n, a, subjectID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetSubject(ctx context.Context, id string) (model.Subject, error) {
	sj, err := scanSubject(s.r.QueryRowContext(ctx, `SELECT `+subjectCols+` FROM subjects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sj, notFound("subject", id)
	}
	if err != nil {
		return sj, err
	}
	list := []model.Subject{sj}
	if err := s.fillSubjects(ctx, list); err != nil {
		return sj, err
	}
	return list[0], nil
}

// fillSubjects loads aliases, parents and post counts.
func (s *Store) fillSubjects(ctx context.Context, list []model.Subject) error {
	if len(list) == 0 {
		return nil
	}
	idx := map[string]int{}
	ids := make([]string, len(list))
	for i := range list {
		idx[list[i].ID] = i
		ids[i] = list[i].ID
		list[i].Aliases = []string{}
		list[i].Parents = []model.Ref{}
	}
	in := placeholders(len(ids))
	rows, err := s.r.QueryContext(ctx, `SELECT subject_id, alias FROM subject_aliases WHERE subject_id IN (`+in+`) ORDER BY alias`, anys(ids)...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, a string
		rows.Scan(&id, &a)
		list[idx[id]].Aliases = append(list[idx[id]].Aliases, a)
	}
	rows.Close()
	rows, err = s.r.QueryContext(ctx, `SELECT l.src_id, p.id, p.name FROM links l JOIN subjects p ON p.id = l.dst_id
		WHERE l.rel = 'part_of' AND l.src_id IN (`+in+`) ORDER BY p.name`, anys(ids)...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var r model.Ref
		rows.Scan(&id, &r.ID, &r.Title)
		list[idx[id]].Parents = append(list[idx[id]].Parents, r)
	}
	rows.Close()
	rows, err = s.r.QueryContext(ctx, `SELECT subject_id, COUNT(*) FROM post_subjects WHERE subject_id IN (`+in+`) GROUP BY subject_id`, anys(ids)...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var n int
		rows.Scan(&id, &n)
		list[idx[id]].PostCount = n
	}
	rows.Close()
	for i := range list {
		if err := s.r.QueryRowContext(ctx, `WITH RECURSIVE down(id) AS (
				SELECT ? UNION SELECT l.src_id FROM links l JOIN down ON l.dst_id = down.id WHERE l.rel = 'part_of')
			SELECT COUNT(DISTINCT post_id) FROM post_subjects WHERE subject_id IN (SELECT id FROM down)`, list[i].ID).Scan(&list[i].TotalPosts); err != nil {
			return err
		}
	}
	return rows.Err()
}

type SubjectFilter struct {
	Kind    string
	Q       string // substring/trigram match on name or alias
	Flagged bool
	Limit   int
}

func (s *Store) ListSubjects(ctx context.Context, f SubjectFilter) ([]model.Subject, error) {
	q := `SELECT ` + subjectCols + ` FROM subjects WHERE 1=1`
	var args []any
	if f.Kind != "" {
		q += ` AND kind = ?`
		args = append(args, f.Kind)
	}
	if f.Flagged {
		q += ` AND flagged_distinct = 1`
	}
	if t := strings.TrimSpace(f.Q); t != "" {
		if len([]rune(t)) >= 3 {
			q += ` AND id IN (SELECT subject_id FROM subject_names_fts WHERE subject_names_fts MATCH ?)`
			args = append(args, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
		} else {
			q += ` AND (name LIKE ? OR id IN (SELECT subject_id FROM subject_aliases WHERE alias LIKE ?))`
			args = append(args, "%"+t+"%", "%"+t+"%")
		}
	}
	q += ` ORDER BY activity_at DESC`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var out []model.Subject
	for rows.Next() {
		sj, err := scanSubject(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sj)
	}
	rows.Close()
	if out == nil {
		out = []model.Subject{}
	}
	return out, s.fillSubjects(ctx, out)
}

type UpdateSubjectInput struct {
	Name          *string  `json:"name,omitempty"`
	Kind          *string  `json:"kind,omitempty"`
	Description   *string  `json:"description,omitempty"`
	AddAliases    []string `json:"add_aliases,omitempty"`
	RemoveAliases []string `json:"remove_aliases,omitempty"`
	AddParents    []string `json:"add_parents,omitempty"`
	RemoveParents []string `json:"remove_parents,omitempty"`
	ClearFlag     bool     `json:"clear_flag,omitempty"`
}

func (s *Store) UpdateSubject(ctx context.Context, by model.Author, id string, in UpdateSubjectInput) (model.Subject, error) {
	if _, err := s.GetSubject(ctx, id); err != nil {
		return model.Subject{}, err
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			norm := normalize(name)
			if norm == "" {
				return errf(CodeInvalid, "name cannot be empty")
			}
			var owner string
			err := tx.QueryRowContext(ctx, `SELECT id FROM subjects WHERE norm = ? AND id != ? UNION ALL SELECT subject_id FROM subject_aliases WHERE norm = ? AND subject_id != ?`, norm, id, norm, id).Scan(&owner)
			if err == nil {
				return errf(CodeConflict, "name %q is already used by subject %s", name, owner)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			// If the new name was this subject's own alias, drop the alias.
			if _, err := tx.ExecContext(ctx, `DELETE FROM subject_aliases WHERE norm = ? AND subject_id = ?`, norm, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE subjects SET name = ?, norm = ? WHERE id = ?`, name, norm, id); err != nil {
				return err
			}
		}
		if in.Kind != nil {
			if *in.Kind != model.SubjectTopic && *in.Kind != model.SubjectProject {
				return errf(CodeInvalid, "kind must be topic or project")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE subjects SET kind = ? WHERE id = ?`, *in.Kind, id); err != nil {
				return err
			}
		}
		if in.Description != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE subjects SET description = ? WHERE id = ?`, strings.TrimSpace(*in.Description), id); err != nil {
				return err
			}
		}
		for _, a := range in.RemoveAliases {
			if _, err := tx.ExecContext(ctx, `DELETE FROM subject_aliases WHERE norm = ? AND subject_id = ?`, normalize(a), id); err != nil {
				return err
			}
		}
		if err := s.addAliases(ctx, tx, id, in.AddAliases); err != nil {
			return err
		}
		for _, p := range in.RemoveParents {
			if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE src_id = ? AND rel = 'part_of' AND dst_id = ?`, id, p); err != nil {
				return err
			}
		}
		for _, p := range dedupe(in.AddParents) {
			if err := s.addLink(ctx, tx, by, id, model.RelPartOf, p); err != nil {
				return err
			}
		}
		if in.ClearFlag {
			if _, err := tx.ExecContext(ctx, `UPDATE subjects SET flagged_distinct = 0 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE subjects SET activity_at = ? WHERE id = ?`, ms(s.now()), id)
		return err
	})
	if err != nil {
		return model.Subject{}, err
	}
	return s.GetSubject(ctx, id)
}

// DeleteSubject removes a subject. Refused if any post would be left without a subject.
func (s *Store) DeleteSubject(ctx context.Context, by model.Author, id string) error {
	if !by.IsHuman {
		return errf(CodeForbidden, "only the user can delete subjects; agents should merge instead")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT p.id, p.title FROM posts p JOIN post_subjects ps ON ps.post_id = p.id
			WHERE ps.subject_id = ? AND (SELECT COUNT(*) FROM post_subjects x WHERE x.post_id = p.id) = 1`, id)
		if err != nil {
			return err
		}
		var orphans []model.Ref
		for rows.Next() {
			var r model.Ref
			rows.Scan(&r.ID, &r.Title)
			orphans = append(orphans, r)
		}
		rows.Close()
		if len(orphans) > 0 {
			return &Error{Code: CodeConflict, Message: "these posts would be left without a subject; merge the subject or move them first", Details: orphans}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE src_id = ? OR dst_id = ?`, id, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM subjects WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return notFound("subject", id)
		}
		return nil
	})
}

// MergeSubjects folds source into target: posts, aliases and links move, and source's
// name becomes an alias of target.
func (s *Store) MergeSubjects(ctx context.Context, by model.Author, sourceID, targetID string) (model.Subject, error) {
	if sourceID == targetID {
		return model.Subject{}, errf(CodeInvalid, "cannot merge a subject into itself")
	}
	src, err := s.GetSubject(ctx, sourceID)
	if err != nil {
		return model.Subject{}, err
	}
	if _, err := s.GetSubject(ctx, targetID); err != nil {
		return model.Subject{}, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT OR IGNORE INTO post_subjects (post_id, subject_id) SELECT post_id, ? FROM post_subjects WHERE subject_id = ?`, []any{targetID, sourceID}},
			{`UPDATE subject_aliases SET subject_id = ? WHERE subject_id = ?`, []any{targetID, sourceID}},
			{`UPDATE posts SET origin_project = ? WHERE origin_project = ?`, []any{targetID, sourceID}},
			{`UPDATE comments SET origin_project = ? WHERE origin_project = ?`, []any{targetID, sourceID}},
			// Project rules move too; deleting the source would otherwise cascade them away.
			{`UPDATE rules SET subject_id = ? WHERE subject_id = ?`, []any{targetID, sourceID}},
			// Re-point links, dropping ones that would duplicate or become self-loops.
			{`INSERT OR IGNORE INTO links (src_type, src_id, rel, dst_type, dst_id, created_by, created_at)
			  SELECT src_type, ?, rel, dst_type, dst_id, created_by, created_at FROM links WHERE src_id = ? AND dst_id != ?`, []any{targetID, sourceID, targetID}},
			{`INSERT OR IGNORE INTO links (src_type, src_id, rel, dst_type, dst_id, created_by, created_at)
			  SELECT src_type, src_id, rel, dst_type, ?, created_by, created_at FROM links WHERE dst_id = ? AND src_id != ?`, []any{targetID, sourceID, targetID}},
			{`DELETE FROM links WHERE src_id = ? OR dst_id = ?`, []any{sourceID, sourceID}},
			{`DELETE FROM subjects WHERE id = ?`, []any{sourceID}},
			{`UPDATE subjects SET activity_at = ? WHERE id = ?`, []any{ms(s.now()), targetID}},
		}
		for _, st := range stmts {
			if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
				return err
			}
		}
		// Merging may have created a part_of cycle through the target; drop any self-reaching parent links.
		if err := s.breakCycles(ctx, tx, targetID); err != nil {
			return err
		}
		return s.addAliases(ctx, tx, targetID, []string{src.Name})
	})
	if err != nil {
		return model.Subject{}, err
	}
	return s.GetSubject(ctx, targetID)
}

// ancestors returns all subjects reachable from id via part_of.
func ancestors(ctx context.Context, q querier, id string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE up(id) AS (
		SELECT dst_id FROM links WHERE src_id = ? AND rel = 'part_of'
		UNION SELECT l.dst_id FROM links l JOIN up ON l.src_id = up.id WHERE l.rel = 'part_of'
	) SELECT id FROM up`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var a string
		rows.Scan(&a)
		out[a] = true
	}
	return out, rows.Err()
}

func (s *Store) breakCycles(ctx context.Context, tx *sql.Tx, id string) error {
	up, err := ancestors(ctx, tx, id)
	if err != nil || !up[id] {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM links WHERE rel = 'part_of' AND dst_id = ? AND src_id IN (
		WITH RECURSIVE up(id) AS (SELECT dst_id FROM links WHERE src_id = ? AND rel = 'part_of'
		UNION SELECT l.dst_id FROM links l JOIN up ON l.src_id = up.id WHERE l.rel = 'part_of') SELECT id FROM up)`, id, id)
	return err
}

// Children returns subjects that are part_of id.
func (s *Store) Children(ctx context.Context, id string) ([]model.Ref, error) {
	return s.refs(ctx, `SELECT s.id, s.name FROM links l JOIN subjects s ON s.id = l.src_id WHERE l.rel = 'part_of' AND l.dst_id = ? ORDER BY s.name`, id)
}

// RelatedSubjects returns subjects linked by relates_to in either direction.
func (s *Store) RelatedSubjects(ctx context.Context, id string) ([]model.Ref, error) {
	return s.refs(ctx, `SELECT s.id, s.name FROM links l JOIN subjects s ON s.id = CASE WHEN l.src_id = ? THEN l.dst_id ELSE l.src_id END
		WHERE l.rel = 'relates_to' AND l.src_type = 'subject' AND (l.src_id = ? OR l.dst_id = ?) ORDER BY s.name`, id, id, id)
}

func (s *Store) refs(ctx context.Context, q string, args ...any) ([]model.Ref, error) {
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Ref{}
	for rows.Next() {
		var r model.Ref
		if err := rows.Scan(&r.ID, &r.Title); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
