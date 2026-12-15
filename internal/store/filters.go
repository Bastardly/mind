package store

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"mind/internal/model"
)

type FilterPreset struct {
	Name           string   `json:"name"`
	HiddenAuthors  []string `json:"hiddenAuthors"`
	HiddenKinds    []string `json:"hiddenKinds"`
	HiddenStatuses []string `json:"hiddenStatuses"`
	Subject        string   `json:"subject"`
	Since          string   `json:"since"`
	HideAbout      bool     `json:"hideAbout"`
	Focus          string   `json:"focus"`
	List           bool     `json:"list"`
}

func (s *Store) FilterPresets(ctx context.Context, a model.Author) ([]FilterPreset, error) {
	if !a.IsHuman {
		return nil, errf(CodeForbidden, "filter presets are personal to the user")
	}
	rows, err := s.r.QueryContext(ctx, `SELECT settings FROM filter_presets WHERE author_id = ? ORDER BY name COLLATE NOCASE, name`, a.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FilterPreset{}
	for rows.Next() {
		var raw string
		var p FilterPreset
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SetFilterPreset(ctx context.Context, a model.Author, p FilterPreset, save bool) error {
	if !a.IsHuman {
		return errf(CodeForbidden, "filter presets are personal to the user")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 80 {
		return errf(CodeInvalid, "enter a preset name of 1–80 characters")
	}
	if !save {
		_, err := s.w.ExecContext(ctx, `DELETE FROM filter_presets WHERE author_id = ? AND name = ?`, a.ID, p.Name)
		return err
	}
	switch p.Since {
	case "", "1", "7", "30", "90":
	default:
		return errf(CodeInvalid, "invalid preset time range")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.w.ExecContext(ctx, `INSERT INTO filter_presets(author_id, name, settings) VALUES (?, ?, ?)
		ON CONFLICT(author_id, name) DO UPDATE SET settings = excluded.settings`, a.ID, p.Name, string(raw))
	return err
}
