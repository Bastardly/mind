package store

import (
	"context"

	"mind/internal/model"
)

func (s *Store) Favorites(ctx context.Context, a model.Author) ([]model.Ref, error) {
	if !a.IsHuman {
		return nil, errf(CodeForbidden, "favorites are personal to the user")
	}
	rows, err := s.r.QueryContext(ctx, `SELECT p.id, p.title FROM favorites f
		JOIN posts p ON p.id = f.post_id WHERE f.author_id = ?
		ORDER BY f.saved_at DESC, p.id DESC`, a.ID)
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

func (s *Store) IsFavorite(ctx context.Context, a model.Author, id string) (bool, error) {
	if !a.IsHuman {
		return false, errf(CodeForbidden, "favorites are personal to the user")
	}
	var saved bool
	err := s.r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM favorites WHERE author_id = ? AND post_id = ?)`, a.ID, id).Scan(&saved)
	return saved, err
}

func (s *Store) SetFavorite(ctx context.Context, a model.Author, id string, save bool) error {
	if !a.IsHuman {
		return errf(CodeForbidden, "favorites are personal to the user")
	}
	if !save {
		_, err := s.w.ExecContext(ctx, `DELETE FROM favorites WHERE author_id = ? AND post_id = ?`, a.ID, id)
		return err
	}
	res, err := s.w.ExecContext(ctx, `INSERT INTO favorites(author_id, post_id, saved_at)
		SELECT ?, id, ? FROM posts WHERE id = ? ON CONFLICT DO NOTHING`, a.ID, ms(s.now()), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		exists, err := s.IsFavorite(ctx, a, id)
		if err != nil {
			return err
		}
		if !exists {
			return notFound("post", id)
		}
	}
	return nil
}
