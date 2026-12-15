package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"mind/internal/model"
)

type CommentResult struct {
	Comment  model.Comment `json:"comment"`
	Warnings []string      `json:"warnings,omitempty"`
}

func scanComment(sc interface{ Scan(...any) error }) (model.Comment, error) {
	var c model.Comment
	var at int64
	err := sc.Scan(&c.ID, &c.PostID, &c.AuthorID, &c.PostedAsUser, &c.Body, &c.PromotedTo, &at, &c.OriginProject)
	c.CreatedAt = fromMS(at)
	return c, err
}

const commentCols = "id, post_id, author_id, posted_as_user, body, COALESCE(promoted_to, ''), created_at, COALESCE(origin_project, '')"

// AddComment appends a journal entry to a post.
func (s *Store) AddComment(ctx context.Context, by model.Author, postID, body string, postedAsUser bool) (CommentResult, error) {
	return s.AddCommentFrom(ctx, by, postID, body, postedAsUser, "")
}

// AddCommentFrom is AddComment with the project the writer's session is working in (see CreatePostInput.OriginProject).
func (s *Store) AddCommentFrom(ctx context.Context, by model.Author, postID, body string, postedAsUser bool, origin string) (CommentResult, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return CommentResult{}, errf(CodeInvalid, "comment body is required")
	}
	warnings, err := s.checkWords("comment", "", body, false)
	if err != nil {
		return CommentResult{}, err
	}
	now := s.now().UTC()
	if postedAsUser && !by.IsHuman {
		return CommentResult{}, errf(CodeInvalid, "agents always write as themselves; posted_as_user and verbatim are only set by the user's own token. Say in the text that it is the user's idea instead")
	}
	c := model.Comment{ID: newID("c_"), PostID: postID, AuthorID: by.ID, PostedAsUser: by.IsHuman, Body: body, CreatedAt: now}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := getPost(ctx, tx, postID); err != nil {
			return err
		}
		c.OriginProject = originProject(ctx, tx, origin)
		if _, err := tx.ExecContext(ctx, `INSERT INTO comments (id, post_id, author_id, posted_as_user, body, created_at, origin_project) VALUES (?,?,?,?,?,?,NULLIF(?, ''))`,
			c.ID, c.PostID, c.AuthorID, b2i(c.PostedAsUser), c.Body, ms(now), c.OriginProject); err != nil {
			return err
		}
		return s.bump(ctx, tx, postID, now)
	})
	return CommentResult{Comment: c, Warnings: warnings}, err
}

// Comments returns a post's journal, oldest first. limit > 0 returns only the latest N.
func (s *Store) Comments(ctx context.Context, postID string, limit int) ([]model.Comment, error) {
	// IDs have random suffixes, so use insertion order for same-millisecond writes.
	q := `SELECT ` + commentCols + ` FROM comments WHERE post_id = ? ORDER BY created_at DESC, rowid DESC`
	args := []any{postID}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Comment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

type PromoteInput struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Why   string `json:"why,omitempty"`
}

// PromoteComment turns a journal entry into its own post: same subjects, linked to the
// original post with refines, and the comment points at the new post.
func (s *Store) PromoteComment(ctx context.Context, by model.Author, commentID string, in PromoteInput) (WriteResult, error) {
	c, err := scanComment(s.r.QueryRowContext(ctx, `SELECT `+commentCols+` FROM comments WHERE id = ?`, commentID))
	if errors.Is(err, sql.ErrNoRows) {
		return WriteResult{}, notFound("comment", commentID)
	}
	if err != nil {
		return WriteResult{}, err
	}
	if c.PromotedTo != "" {
		return WriteResult{}, errf(CodeConflict, "comment was already promoted to %s", c.PromotedTo)
	}
	parent, err := s.GetPost(ctx, c.PostID)
	if err != nil {
		return WriteResult{}, err
	}
	subjects := make([]string, len(parent.Subjects))
	for i, r := range parent.Subjects {
		subjects[i] = r.ID
	}
	res, err := s.CreatePost(ctx, by, CreatePostInput{Kind: in.Kind, Title: in.Title, Body: c.Body, Why: in.Why,
		Subjects: subjects, PostedAsUser: c.PostedAsUser && by.IsHuman, // an agent promoting it writes as itself
		OriginProject: c.OriginProject})
	if err != nil {
		return WriteResult{}, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE comments SET promoted_to = ? WHERE id = ?`, res.Post.ID, commentID); err != nil {
			return err
		}
		return s.addLink(ctx, tx, by, res.Post.ID, model.RelRefines, parent.ID)
	})
	return res, err
}
