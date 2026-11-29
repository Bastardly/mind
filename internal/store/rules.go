package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"mind/internal/model"
)

// Rules land in every agent's context, so they stay short and few.
const (
	RuleMaxWords = 80
	MaxRules     = 30
)

func (s *Store) ListRules(ctx context.Context) ([]model.Rule, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT id, body, created_at, updated_at FROM rules ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Rule{}
	for rows.Next() {
		var r model.Rule
		var c, u int64
		if err := rows.Scan(&r.ID, &r.Body, &c, &u); err != nil {
			return nil, err
		}
		r.CreatedAt, r.UpdatedAt = fromMS(c), fromMS(u)
		out = append(out, r)
	}
	return out, rows.Err()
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
		return "", &Error{Code: CodeTooLong, Message: fmt.Sprintf("a rule is %d words; the limit is %d, because every agent reads all rules at the start of each session", n, RuleMaxWords),
			Details: map[string]int{"words": n, "hard": RuleMaxWords}}
	}
	return body, nil
}

func (s *Store) CreateRule(ctx context.Context, by model.Author, body string) (model.Rule, error) {
	body, err := checkRule(by, body)
	if err != nil {
		return model.Rule{}, err
	}
	now := s.now()
	r := model.Rule{ID: newID("r_"), Body: body, CreatedAt: now, UpdatedAt: now}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rules`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxRules {
			return errf(CodeInvalid, "there are already %d rules; merge or remove some first", n)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO rules (id, body, created_by, created_at, updated_at) VALUES (?,?,?,?,?)`, r.ID, r.Body, by.ID, ms(now), ms(now))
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
	var r model.Rule
	var c, u int64
	err = s.r.QueryRowContext(ctx, `SELECT id, body, created_at, updated_at FROM rules WHERE id = ?`, id).Scan(&r.ID, &r.Body, &c, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errf(CodeNotFound, "no rule %s", id)
	}
	r.CreatedAt, r.UpdatedAt = fromMS(c), fromMS(u)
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
