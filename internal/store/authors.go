package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"

	"mind/internal/model"
)

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func hashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return "mind_" + base64.RawURLEncoding.EncodeToString(b)
}

const authorCols = "id, name, color, is_human, revoked, COALESCE(project_id, ''), created_at"

func scanAuthor(sc interface{ Scan(...any) error }) (model.Author, error) {
	var a model.Author
	var created int64
	err := sc.Scan(&a.ID, &a.Name, &a.Color, &a.IsHuman, &a.Revoked, &a.ProjectID, &created)
	a.CreatedAt = fromMS(created)
	return a, err
}

// CreateAuthor creates an author and returns it with its plaintext token (shown once).
func (s *Store) CreateAuthor(ctx context.Context, name, color string, human bool, projectID string) (model.Author, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.Author{}, "", errf(CodeInvalid, "author name is required")
	}
	if !colorRe.MatchString(color) {
		return model.Author{}, "", errf(CodeInvalid, "color must look like #ff9a3c")
	}
	if projectID != "" {
		if _, err := s.GetSubject(ctx, projectID); err != nil {
			return model.Author{}, "", err
		}
	}
	tok := newToken()
	a := model.Author{ID: newID("a_"), Name: name, Color: strings.ToLower(color), IsHuman: human, ProjectID: projectID, CreatedAt: s.now().UTC()}
	_, err := s.w.ExecContext(ctx, `INSERT INTO authors (id, name, color, token_hash, is_human, project_id, created_at) VALUES (?,?,?,?,?,NULLIF(?, ''),?)`,
		a.ID, a.Name, a.Color, hashToken(tok), b2i(human), projectID, ms(a.CreatedAt))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Author{}, "", errf(CodeConflict, "an author named %q already exists", name)
		}
		return model.Author{}, "", err
	}
	return a, tok, nil
}

// RotateToken issues a new token for an author (also un-revokes).
func (s *Store) RotateToken(ctx context.Context, name string) (model.Author, string, error) {
	a, err := s.AuthorByName(ctx, name)
	if err != nil {
		return a, "", err
	}
	tok := newToken()
	_, err = s.w.ExecContext(ctx, `UPDATE authors SET token_hash = ?, revoked = 0 WHERE id = ?`, hashToken(tok), a.ID)
	return a, tok, err
}

// AuthorByToken resolves a bearer token. Revoked or unknown tokens give CodeUnauthorized.
func (s *Store) AuthorByToken(ctx context.Context, tok string) (model.Author, error) {
	row := s.r.QueryRowContext(ctx, `SELECT `+authorCols+` FROM authors WHERE token_hash = ?`, hashToken(tok))
	a, err := scanAuthor(row)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && a.Revoked) {
		return model.Author{}, errf(CodeUnauthorized, "invalid token")
	}
	return a, err
}

func (s *Store) AuthorByName(ctx context.Context, name string) (model.Author, error) {
	a, err := scanAuthor(s.r.QueryRowContext(ctx, `SELECT `+authorCols+` FROM authors WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return a, notFound("author", name)
	}
	return a, err
}

func (s *Store) HumanAuthor(ctx context.Context) (model.Author, bool, error) {
	a, err := scanAuthor(s.r.QueryRowContext(ctx, `SELECT `+authorCols+` FROM authors WHERE is_human = 1 ORDER BY created_at LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (s *Store) ListAuthors(ctx context.Context) ([]model.Author, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT `+authorCols+` FROM authors ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Author
	for rows.Next() {
		a, err := scanAuthor(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) RevokeAuthor(ctx context.Context, name string) error {
	res, err := s.w.ExecContext(ctx, `UPDATE authors SET revoked = 1 WHERE name = ? AND is_human = 0`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound("agent", name)
	}
	return nil
}
