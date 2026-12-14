package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"mind/internal/guide"
	"mind/internal/model"
)

const priorityLimit = 5

type FocusInput struct {
	Subject   string `json:"subject" jsonschema:"topic id under the current project"`
	Objective string `json:"objective,omitempty" jsonschema:"short current goal (max 200 characters)"`
	ReviewOn  string `json:"review_on,omitempty" jsonschema:"optional YYYY-MM-DD UTC"`
	Remove    bool   `json:"remove,omitempty"`
}

type Focus struct {
	Project   string `json:"project"`
	Subject   string `json:"subject"`
	Title     string `json:"title"`
	Author    string `json:"author"`
	SetBy     string `json:"set_by"`
	UserSet   bool   `json:"user_set"`
	Objective string `json:"objective"`
	ReviewOn  string `json:"review_on"`
	Due       bool   `json:"due"`
}

func (s *Store) SetFocus(ctx context.Context, a model.Author, project string, in FocusInput) error {
	in.Objective = strings.TrimSpace(in.Objective)
	if len([]rune(in.Objective)) > 200 {
		return errf(CodeInvalid, "objective exceeds 200 characters")
	}
	if in.ReviewOn != "" {
		if _, err := time.Parse(time.DateOnly, in.ReviewOn); err != nil {
			return errf(CodeInvalid, "review_on must be YYYY-MM-DD")
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var valid bool
		var owner string
		var count int
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_topics WHERE project_id=? AND subject_id=?),
			COALESCE((SELECT author_id FROM project_focus WHERE project_id=? AND subject_id=?),''),
			(SELECT count(*) FROM project_focus JOIN project_topics USING(project_id,subject_id) WHERE project_id=?)`,
			project, in.Subject, project, in.Subject, project).Scan(&valid, &owner, &count)
		if err != nil {
			return err
		}
		if !valid {
			return errf(CodeInvalid, "focus requires a topic under this project")
		}
		if !a.IsHuman && owner != "" && owner != a.ID {
			return errf(CodeForbidden, "agents can only change their own focus entries")
		}
		if in.Remove {
			_, err = tx.ExecContext(ctx, `DELETE FROM project_focus WHERE project_id=? AND subject_id=?`, project, in.Subject)
			return err
		}
		if owner == "" && count >= priorityLimit {
			return errf(CodeConflict, "remove a focus first (maximum %d per project)", priorityLimit)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO project_focus(project_id,subject_id,author_id,objective,review_on)
			VALUES(?,?,?,?,?) ON CONFLICT(project_id,subject_id) DO UPDATE SET author_id=excluded.author_id,
			objective=excluded.objective, review_on=excluded.review_on`, project, in.Subject, a.ID, in.Objective, in.ReviewOn)
		return err
	})
}

func (s *Store) focus(ctx context.Context, scope string) ([]Focus, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT f.project_id,f.subject_id,s.name,f.author_id,a.name,a.is_human,f.objective,f.review_on
		FROM project_focus f JOIN project_topics USING(project_id,subject_id) JOIN subjects s ON s.id=f.subject_id
		JOIN authors a ON a.id=f.author_id
		WHERE ?='' OR f.project_id=? OR f.subject_id=? ORDER BY a.is_human DESC,f.project_id,s.name,f.subject_id`, scope, scope, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	today := s.now().UTC().Format(time.DateOnly)
	var out []Focus
	for rows.Next() {
		var f Focus
		if err := rows.Scan(&f.Project, &f.Subject, &f.Title, &f.Author, &f.SetBy, &f.UserSet, &f.Objective, &f.ReviewOn); err != nil {
			return nil, err
		}
		f.Due = f.ReviewOn != "" && f.ReviewOn <= today
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) SetPin(ctx context.Context, a model.Author, scope, post string, pin bool) error {
	if !a.IsHuman {
		return errf(CodeForbidden, "only the user manages shared pins")
	}
	if !pin {
		_, err := s.w.ExecContext(ctx, `DELETE FROM shared_pins WHERE subject_id=? AND post_id=?`, scope, post)
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var valid bool
		var count int
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pin_targets t JOIN posts p ON p.id=t.post_id
			WHERE t.subject_id=? AND t.post_id=? AND p.status IN ('active','parked')),
			(SELECT count(*) FROM shared_pins JOIN pin_targets USING(subject_id,post_id) WHERE subject_id=? AND post_id<>?)`,
			scope, post, scope, post).Scan(&valid, &count)
		if err != nil {
			return err
		}
		if !valid {
			return errf(CodeInvalid, "pin an active or parked post filed on this subject or in this project")
		}
		if count >= priorityLimit {
			return errf(CodeConflict, "unpin a post first (maximum %d per subject or project)", priorityLimit)
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO shared_pins(subject_id,post_id) VALUES(?,?)`, scope, post)
		return err
	})
}

const validPins = `SELECT post_id FROM shared_pins JOIN pin_targets USING(subject_id,post_id) WHERE subject_id=?`

func (s *Store) pinScopes(ctx context.Context) (map[string][]string, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT post_id,subject_id FROM shared_pins
		JOIN pin_targets USING(subject_id,post_id) ORDER BY post_id,subject_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pins := map[string][]string{}
	for rows.Next() {
		var post, scope string
		if err := rows.Scan(&post, &scope); err != nil {
			return nil, err
		}
		pins[post] = append(pins[post], scope)
	}
	return pins, rows.Err()
}

func (s *Store) priorities(ctx context.Context, scope string) ([]Focus, []model.Post, error) {
	f, err := s.focus(ctx, scope)
	if err != nil {
		return nil, nil, err
	}
	pins, err := s.queryPosts(ctx, `SELECT `+postSelect+` FROM posts WHERE id IN (`+validPins+`) ORDER BY activity_at DESC,id`, scope)
	return f, pins, err
}

func writeFocus(w *strings.Builder, focus []Focus) {
	if len(focus) == 0 {
		return
	}
	w.WriteString("\n## Current focus\n" + guide.FocusGuidance + "\n")
	writeFocusEntries(w, focus)
}

func writeFocusEntries(w *strings.Builder, focus []Focus) {
	for _, f := range focus {
		who := "agent " + f.SetBy
		if f.UserSet {
			who = "the user"
		}
		fmt.Fprintf(w, "- **Set by %s**: %s (%s, project %s)", who, f.Title, f.Subject, f.Project)
		if f.Objective != "" {
			fmt.Fprintf(w, ": %s", oneLine(f.Objective, 200))
		}
		if f.ReviewOn != "" {
			fmt.Fprintf(w, " · review %s", f.ReviewOn)
			if f.Due {
				w.WriteString(" (due; check relevance, not expired)")
			}
		}
		w.WriteString("\n")
	}
}
