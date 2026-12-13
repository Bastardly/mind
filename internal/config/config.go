// Package config loads mind.toml.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Server Server `toml:"server"`
	Backup Backup `toml:"backup"`
	Files  Files  `toml:"files"`
	Limits Limits `toml:"limits"`
	User   User   `toml:"user"`
}

type Server struct {
	Bind           string   `toml:"bind"`
	Port           int      `toml:"port"`
	DB             string   `toml:"db"`
	AllowedHosts   []string `toml:"allowed_hosts"`
	AllowedOrigins []string `toml:"allowed_origins"`
	AgentsDir      string   `toml:"agents_dir"`
}

type Backup struct {
	Dir  string `toml:"dir"`
	Keep int    `toml:"keep"`
}

// Files are attachments (images, webm videos) for posts and journal entries. They are kept on
// disk, not in the database, so they aren't in the backups.
type Files struct {
	Dir   string `toml:"dir"`
	MaxMB int    `toml:"max_mb"` // largest single upload
	// Daily cleanup: remove files no post refers to any more, or only deleted posts and issues
	// closed (resolved, rejected, archived) more than GraceDays ago. Files younger than GraceDays
	// are always kept.
	Prune     bool `toml:"prune"`
	GraceDays int  `toml:"grace_days"`
}

// Grace is how long unreferenced files and closed issues' files are kept.
func (f Files) Grace() time.Duration { return time.Duration(max(f.GraceDays, 0)) * 24 * time.Hour }

type Limits struct {
	CommentSoft int `toml:"comment_soft"`
	CommentHard int `toml:"comment_hard"`
	PostSoft    int `toml:"post_soft"`
	PostHard    int `toml:"post_hard"`
	SummarySoft int `toml:"summary_soft"`
	SummaryHard int `toml:"summary_hard"`
	// Posts the user writes themselves (in the UI or REST with their own token). Agents keep
	// the post/summary limits above, even when recording the user's idea.
	UserPostSoft int `toml:"user_post_soft"`
	UserPostHard int `toml:"user_post_hard"`
}

type User struct {
	Name  string `toml:"name"`
	Color string `toml:"color"`
}

func Default() Config {
	return Config{
		Server: Server{Bind: "127.0.0.1", Port: 5179, DB: "./data/mind.db", AgentsDir: "./agents"},
		Backup: Backup{Dir: "./data/backups", Keep: 14},
		Files:  Files{Dir: "./data/files", MaxMB: 50, Prune: true, GraceDays: 7},
		Limits: Limits{CommentSoft: 100, CommentHard: 200, PostSoft: 250, PostHard: 500, SummarySoft: 400, SummaryHard: 800, UserPostSoft: 500, UserPostHard: 1000},
		User:   User{Name: "user", Color: "#ffffff"},
	}
}

// Load reads path on top of the defaults. A missing file is not an error.
func Load(path string) (Config, error) {
	c := Default()
	if _, err := toml.DecodeFile(path, &c); err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

func (s Server) Addr() string { return net.JoinHostPort(s.Bind, fmt.Sprint(s.Port)) }

// IsLoopback reports whether the server only listens on loopback.
func (s Server) IsLoopback() bool {
	if s.Bind == "localhost" {
		return true
	}
	ip := net.ParseIP(s.Bind)
	return ip != nil && ip.IsLoopback()
}

// BaseURL is the URL agents should use to reach the server.
func (s Server) BaseURL() string {
	host := s.Bind
	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, fmt.Sprint(s.Port))
}
