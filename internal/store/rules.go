package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"mind/internal/model"
)

// Rules land in every agent's context, so they stay short. Global rules reach every session and
// are capped; project rules only reach sessions in that project, and the user decides how many.
const (
	RuleMaxWords = 80
	MaxRules     = 30 // global rules
)

const ruleCols = "id, body, COALESCE(subject_id, ''), section, created_at, updated_at"

func scanRule(sc interface{ Scan(...any) error }) (model.Rule, error) {
	var r model.Rule
	var c, u int64
	err := sc.Scan(&r.ID, &r.Body, &r.Project, &r.Section, &c, &u)
	r.CreatedAt, r.UpdatedAt = fromMS(c), fromMS(u)
	return r, err
}

// ListRules returns the global rules (project "") or one project's rules and setup.
func (s *Store) ListRules(ctx context.Context, project string) ([]model.Rule, error) {
	if project == "" {
		return s.queryRules(ctx, `SELECT `+ruleCols+` FROM rules WHERE subject_id IS NULL ORDER BY created_at, id`)
	}
	return s.queryRules(ctx, `SELECT `+ruleCols+` FROM rules WHERE subject_id = ? ORDER BY section, created_at, id`, project)
}

// AllRules returns every rule, global first, then grouped by project.
func (s *Store) AllRules(ctx context.Context) ([]model.Rule, error) {
	return s.queryRules(ctx, `SELECT `+ruleCols+` FROM rules ORDER BY subject_id IS NOT NULL, subject_id, section, created_at, id`)
}

func (s *Store) queryRules(ctx context.Context, q string, args ...any) ([]model.Rule, error) {
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// splitRules separates a project's rules from its setup.
func splitRules(rs []model.Rule) (rules, setup []model.Rule) {
	for _, r := range rs {
		if r.Section == model.RuleSectionSetup {
			setup = append(setup, r)
		} else {
			rules = append(rules, r)
		}
	}
	return rules, setup
}

func checkRule(by model.Author, body string) (string, error) {
	if !by.IsHuman {
		return "", errf(CodeForbidden, "only the user writes the rules for agents")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "", errf(CodeInvalid, "a rule needs some text")
	}
	if n := wordCount(body); n > RuleMaxWords {
		return "", &Error{Code: CodeTooLong, Message: fmt.Sprintf("a rule is %d words; the limit is %d, because agents read all rules at the start of each session", n, RuleMaxWords),
			Details: map[string]int{"words": n, "hard": RuleMaxWords}}
	}
	return body, nil
}

// RuleInput creates a rule. Project is a project subject's id (or exact name/alias); empty for a
// global rule. Section is rule (default) or setup; setup needs a project.
type RuleInput struct {
	Body    string `json:"body"`
	Project string `json:"project,omitempty"`
	Section string `json:"section,omitempty"`
}

func (s *Store) CreateRule(ctx context.Context, by model.Author, in RuleInput) (model.Rule, error) {
	body, err := checkRule(by, in.Body)
	if err != nil {
		return model.Rule{}, err
	}
	if in.Section == "" {
		in.Section = model.RuleSectionRule
	}
	if in.Section != model.RuleSectionRule && in.Section != model.RuleSectionSetup {
		return model.Rule{}, errf(CodeInvalid, "section must be rule or setup")
	}
	if in.Section == model.RuleSectionSetup && in.Project == "" {
		return model.Rule{}, errf(CodeInvalid, "setup belongs to a project; pass project")
	}
	now := s.now()
	r := model.Rule{ID: newID("r_"), Body: body, Section: in.Section, CreatedAt: now, UpdatedAt: now}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if in.Project != "" {
			ids, err := s.resolveSubjects(ctx, tx, []string{in.Project})
			if err != nil {
				return err
			}
			var kind string
			if err := tx.QueryRowContext(ctx, `SELECT kind FROM subjects WHERE id = ?`, ids[0]).Scan(&kind); err != nil {
				return err
			}
			if kind != model.SubjectProject {
				return errf(CodeInvalid, "rules can only belong to a project, and %s is not one", ids[0])
			}
			r.Project = ids[0]
		} else {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rules WHERE subject_id IS NULL`).Scan(&n); err != nil {
				return err
			}
			if n >= MaxRules {
				return errf(CodeInvalid, "there are already %d global rules; merge or remove some first, or make it a project rule", n)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO rules (id, body, subject_id, section, created_by, created_at, updated_at) VALUES (?,?,NULLIF(?, ''),?,?,?,?)`,
			r.ID, r.Body, r.Project, r.Section, by.ID, ms(now), ms(now))
		return err
	})
	return r, err
}

func (s *Store) UpdateRule(ctx context.Context, by model.Author, id, body string) (model.Rule, error) {
	body, err := checkRule(by, body)
	if err != nil {
		return model.Rule{}, err
	}
	now := s.now()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rules SET body = ?, updated_at = ? WHERE id = ?`, body, ms(now), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errf(CodeNotFound, "no rule %s", id)
		}
		return nil
	})
	if err != nil {
		return model.Rule{}, err
	}
	r, err := scanRule(s.r.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM rules WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errf(CodeNotFound, "no rule %s", id)
	}
	return r, err
}

func (s *Store) DeleteRule(ctx context.Context, by model.Author, id string) error {
	if !by.IsHuman {
		return errf(CodeForbidden, "only the user writes the rules for agents")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM rules WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errf(CodeNotFound, "no rule %s", id)
		}
		return nil
	})
}
