// Package model holds the core types and enums shared by the store, REST API and MCP server.
package model

import (
	"strings"
	"time"
)

// Post kinds.
const (
	KindIdea       = "idea"
	KindDecision   = "decision"
	KindConclusion = "conclusion"
	KindQuestion   = "question"
	KindIssue      = "issue"
	KindSummary    = "summary"
	KindExternal   = "external" // a fact from outside that frames a subject; only the user writes these
)

var PostKinds = []string{KindIdea, KindDecision, KindConclusion, KindQuestion, KindIssue, KindSummary, KindExternal}

// Post statuses.
const (
	StatusActive     = "active"
	StatusParked     = "parked"
	StatusAnswered   = "answered"
	StatusResolved   = "resolved"
	StatusRejected   = "rejected"
	StatusSuperseded = "superseded"
	StatusArchived   = "archived"
)

var PostStatuses = []string{StatusActive, StatusParked, StatusAnswered, StatusResolved, StatusRejected, StatusSuperseded, StatusArchived}

// LiveStatus reports whether a post with this status still counts (e.g. for open contradictions).
func LiveStatus(s string) bool {
	return s == StatusActive || s == StatusParked || s == StatusAnswered || s == StatusResolved
}

// Subject kinds.
const (
	SubjectTopic   = "topic"
	SubjectProject = "project"
)

// Link relations.
const (
	RelRelatesTo   = "relates_to"
	RelRefines     = "refines"
	RelContradicts = "contradicts"
	RelSupersedes  = "supersedes"
	RelAnswers     = "answers"
	RelPartOf      = "part_of"
)

// Node types, derived from ID prefixes.
const (
	TypeSubject = "subject"
	TypePost    = "post"
	TypeComment = "comment"
	TypeAuthor  = "author"
)

// AllowedRels maps "srcType>dstType" to the relations permitted between them.
var AllowedRels = map[string][]string{
	TypePost + ">" + TypePost:       {RelRelatesTo, RelRefines, RelContradicts, RelSupersedes, RelAnswers},
	TypeSubject + ">" + TypeSubject: {RelPartOf, RelRelatesTo},
}

// TypeOf returns the node type for a prefixed ID, or "" if unknown.
func TypeOf(id string) string {
	switch {
	case strings.HasPrefix(id, "s_"):
		return TypeSubject
	case strings.HasPrefix(id, "p_"):
		return TypePost
	case strings.HasPrefix(id, "c_"):
		return TypeComment
	case strings.HasPrefix(id, "a_"):
		return TypeAuthor
	}
	return ""
}

type Author struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	IsHuman   bool      `json:"is_human"`
	Revoked   bool      `json:"revoked,omitempty"`
	ProjectID string    `json:"project_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Subject struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Kind            string    `json:"kind"`
	Description     string    `json:"description"`
	Aliases         []string  `json:"aliases"`
	Parents         []Ref     `json:"parents"`
	CreatedBy       string    `json:"created_by"`
	CreatedAt       time.Time `json:"created_at"`
	ActivityAt      time.Time `json:"activity_at"`
	FlaggedDistinct bool      `json:"flagged_distinct,omitempty"`
	PostCount       int       `json:"post_count"`  // posts directly on this subject
	TotalPosts      int       `json:"total_posts"` // including sub-subjects
}

// Ref is a lightweight pointer to a node.
type Ref struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Post struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	Why          string `json:"why,omitempty"`
	Status       string `json:"status"`
	Reason       string `json:"reason,omitempty"`
	AuthorID     string `json:"author_id"`
	PostedAsUser bool   `json:"posted_as_user"`
	Verbatim     bool   `json:"verbatim"`
	Version      int    `json:"version"`
	Subjects     []Ref  `json:"subjects"`
	// OriginProject is the project (subject id) of the session that wrote the post; empty if unknown.
	OriginProject string    `json:"origin_project,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ActivityAt    time.Time `json:"activity_at"`
}

// Rule is one of the user's instructions for agents. Global rules (no project) are shown on the
// galaxy's Center; project rules and setup on the project's panel.
type Rule struct {
	ID        string    `json:"id"`
	Body      string    `json:"body"`
	Project   string    `json:"project,omitempty"` // subject id; empty for a global rule
	Section   string    `json:"section"`           // rule | setup
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	RuleSectionRule  = "rule"
	RuleSectionSetup = "setup"
)

type Comment struct {
	ID            string    `json:"id"`
	PostID        string    `json:"post_id"`
	AuthorID      string    `json:"author_id"`
	PostedAsUser  bool      `json:"posted_as_user"`
	Body          string    `json:"body"`
	PromotedTo    string    `json:"promoted_to,omitempty"`
	OriginProject string    `json:"origin_project,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type Link struct {
	SrcType   string    `json:"src_type"`
	SrcID     string    `json:"src_id"`
	Rel       string    `json:"rel"`
	DstType   string    `json:"dst_type"`
	DstID     string    `json:"dst_id"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

type Revision struct {
	PostID    string    `json:"post_id"`
	Version   int       `json:"version"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Why       string    `json:"why,omitempty"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	EditorID  string    `json:"editor_id"`
	CreatedAt time.Time `json:"created_at"`
}

// Candidate is a possible duplicate subject.
type Candidate struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Matched string  `json:"matched"` // the name or alias that matched
	Score   float64 `json:"score"`
	Why     string  `json:"why"`
}

// Similar is a possibly-overlapping post.
type Similar struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Kind   string  `json:"kind"`
	Status string  `json:"status"`
	Score  float64 `json:"score"`
}

func Contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
