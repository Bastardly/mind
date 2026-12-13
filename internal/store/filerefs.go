package store

import (
	"context"
	"time"
)

// closedIssue is SQL for an issue that is done with: its attachments may be cleaned up.
const closedIssue = `(p.kind = 'issue' AND p.status IN ('resolved', 'rejected', 'archived'))`

// FileRefTexts returns the texts that keep attachment files alive: body and why of every post,
// and its journal, except issues that were closed (resolved, rejected, archived) and haven't been
// touched since closedBefore. Deleted posts are gone, so they keep nothing. Revisions don't count:
// an old version showing "404 File Not Found" is fine.
func (s *Store) FileRefTexts(ctx context.Context, closedBefore time.Time) ([]string, error) {
	keep := `NOT (` + closedIssue + ` AND p.activity_at < ?)`
	var out []string
	rows, err := s.r.QueryContext(ctx, `SELECT p.body, p.why FROM posts p WHERE `+keep, ms(closedBefore))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var body, why string
		if err := rows.Scan(&body, &why); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, body, why)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.r.QueryContext(ctx, `SELECT c.body FROM comments c JOIN posts p ON p.id = c.post_id WHERE `+keep, ms(closedBefore))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}
