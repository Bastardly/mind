// Package mcpsrv exposes the mind as MCP tools over streamable HTTP.
package mcpsrv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mind/internal/api"
	"mind/internal/files"
	"mind/internal/guide"
	"mind/internal/model"
	"mind/internal/store"
)

// Handler returns the /mcp HTTP handler, authenticated with the same bearer tokens as REST.
func Handler(st *store.Store, fstore *files.Store, version string) http.Handler {
	// A server per new session, so its instructions include the user's current rules.
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return NewServer(st, fstore, version, st.Instructions(r.Context())) }, &mcp.StreamableHTTPOptions{
		SessionTimeout: 30 * time.Minute,
	})
	verify := func(ctx context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
		a, err := st.AuthorByToken(ctx, tok)
		if err != nil {
			if e, ok := store.AsError(err); ok && e.Code == store.CodeUnauthorized {
				return nil, auth.ErrInvalidToken
			}
			return nil, err
		}
		return &auth.TokenInfo{UserID: a.ID, Extra: map[string]any{"author": a}}, nil
	}
	return auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}

func NewServer(st *store.Store, fstore *files.Store, version, instructions string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "mind", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	t := &tools{st: st, files: fstore}
	add(srv, "set_focus", "Set the current project's focus on a descendant topic. Only for sustained work, not every task. Replaces the objective and review date; remove=true clears it. Agents can only change their own entries.", t.setFocus)
	add(srv, "orient", "Start-of-session overview: who you are, projects, recently active subjects, open questions and issues. Call once per session; pass project if this workspace's CLAUDE.md names one.", t.orient)
	add(srv, "search", "Full-text search over posts, journal comments and subject names. Optional filters. Empty q lists recent posts matching the filters.", t.search)
	add(srv, "discover_related", "Read-only: find possible leads in other projects after orient, each with the words it matched. Give an error, technology, symptom in general terms or a post ID. A larger budget returns more leads. Verify sources; matches are not proven solutions.", t.discoverRelated)
	add(srv, "match_subjects", "Find existing subjects similar to a name (by name, alias, plural, spelling). Always call before create_subject. Returns scored candidates; score ≥0.8 is a likely duplicate.", t.match)
	addRich(srv, "get_context", "Get context for a subject id (s_…): ranked bundle of external context (outside facts the user recorded), decisions, open contradictions, open issues, conclusions, open questions, ideas, summaries and recent journal entries. Or for a post id (p_…): the post with links and full journal, plus the images attached to it and its journal (a video shows as a sheet of frames).", t.context)
	add(srv, "create_subject", "Create a subject (kind=topic, or kind=project for a project). Fails with candidates if a similar subject exists; reuse it, or pass distinct_from with the candidate ids if it truly is different.", t.createSubject)
	add(srv, "update_subject", "Edit a subject: rename, description, kind, aliases, parent subjects (part_of), or merge it into another subject (merge_into) to fix duplicates.", t.updateSubject)
	add(srv, "create_post", "Create a post on ≥1 subject. Use ONLY for: an idea the user states (kind=idea, written as you; say it's the user's idea), a decision or conclusion (needs why), an open question, a problem to fix later (kind=issue), or an end-of-session summary. Otherwise use add_comment. Check the returned 'similar' posts.", t.createPost)
	add(srv, "update_post", "Edit a post. Requires its current version. Change status (rejected/superseded need a reason), content, or attach/detach subjects.", t.updatePost)
	add(srv, "add_comment", "Add a short journal entry (≤100 words) to an existing post: progress, nuance, details, the user's reaction. Prefer this over creating posts.", t.addComment)
	addRich(srv, "get_file", "Look at a file attached to a post or journal entry, given as ![name](/api/files/<sha256>.<ext>) in the text: pass the URL, <sha256>.<ext> or the bare sha256. Returns the image (scaled down if large), or for a webm video a sheet of frames from it.", t.getFile)
	add(srv, "link", "Link two posts (relates_to, refines, contradicts, supersedes, answers) or two subjects (part_of, relates_to). src→dst: e.g. decision supersedes old idea; decision answers question (→ answered) or issue (→ resolved); sub-subject part_of project. remove=true deletes the link.", t.link)
	return srv
}

func add[In any](srv *mcp.Server, name, desc string, fn func(context.Context, model.Author, In) (string, error)) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		a, err := authorOf(req)
		if err != nil {
			return nil, nil, err
		}
		text, err := fn(ctx, a, in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}

// addRich is add for tools that return more than text (images).
func addRich[In any](srv *mcp.Server, name, desc string, fn func(context.Context, model.Author, In) ([]mcp.Content, error)) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		a, err := authorOf(req)
		if err != nil {
			return nil, nil, err
		}
		content, err := fn(ctx, a, in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return &mcp.CallToolResult{Content: content}, nil, nil
	})
}

func text(s string) []mcp.Content { return []mcp.Content{&mcp.TextContent{Text: s}} }

func authorOf(req *mcp.CallToolRequest) (model.Author, error) {
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		if a, ok := req.Extra.TokenInfo.Extra["author"].(model.Author); ok {
			return a, nil
		}
	}
	return model.Author{}, errors.New("unauthenticated")
}

func errorResult(err error) *mcp.CallToolResult {
	msg := err.Error()
	if e, ok := store.AsError(err); ok {
		msg = fmt.Sprintf("%s: %s", e.Code, e.Message)
		if e.Details != nil {
			b, _ := json.MarshalIndent(e.Details, "", "  ")
			msg += "\n" + string(b)
		}
	} else {
		msg = "internal error: " + msg
	}
	r := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
	r.IsError = true
	return r
}

func asJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), err
}

// tools is created once per MCP session (see Handler), so it can remember the session's project.
type tools struct {
	st    *store.Store
	files *files.Store

	mu      sync.Mutex
	project string // the project orient resolved for this session
}

// origin is the project this session works in: what orient resolved, else the agent's default.
func (t *tools) origin(a model.Author) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.project != "" {
		return t.project
	}
	return a.ProjectID
}

// ---- inputs ----

type orientIn struct {
	Project string `json:"project,omitempty" jsonschema:"this workspace's project: subject id or exact name (from CLAUDE.md, if it names one). Scopes open questions and issues to it."`
}

type discoveryIn struct {
	Q      string  `json:"q,omitempty" jsonschema:"problem or alternative terms; first 24 distinct searchable words, any may match"`
	ID     string  `json:"id,omitempty" jsonschema:"seed post ID; excludes linked posts. Without q also uses recent and relevant journal terms"`
	Budget *string `json:"budget,omitempty" jsonschema:"brief (default, 3 leads), standard (10), deep (25) or 512-100000 estimated tokens"`
}

func (t *tools) discoverRelated(ctx context.Context, a model.Author, in discoveryIn) (string, error) {
	var budget store.ContextBudget
	if in.Budget != nil {
		b, err := store.ParseContextBudget(*in.Budget)
		if err != nil {
			return "", err
		}
		budget = b
	}
	return t.st.DiscoverRelated(ctx, t.origin(a), in.ID, in.Q, budget)
}

type searchIn struct {
	Q       string `json:"q,omitempty" jsonschema:"search text; every word must match, last word is a prefix"`
	Kind    string `json:"kind,omitempty" jsonschema:"post kind: idea, decision, conclusion, question, issue, summary, external"`
	Status  string `json:"status,omitempty" jsonschema:"active, parked, answered, resolved, rejected, superseded, archived, or 'live' (active/parked/answered/resolved)"`
	Subject string `json:"subject,omitempty" jsonschema:"restrict to a subject id"`
	Author  string `json:"author,omitempty" jsonschema:"author name or id"`
	Since   string `json:"since,omitempty" jsonschema:"RFC3339, YYYY-MM-DD, or lookback like 24h / 7d"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max results (default 30)"`
}

type matchIn struct {
	Name string `json:"name" jsonschema:"the subject name you are about to use"`
}

type contextIn struct {
	FromOther  bool    `json:"from_other,omitempty" jsonschema:"projects only: posts filed here or below but written from another project; optionally combine with since"`
	Trail      bool    `json:"trail,omitempty" jsonschema:"post only: return a two-hop decision trail instead of the journal and attachments"`
	Since      string  `json:"since,omitempty" jsonschema:"subjects only: catch up on posts active across this subject and descendants, including closed posts (7d, 24h, YYYY-MM-DD or RFC3339)"`
	ID         string  `json:"id" jsonschema:"subject id (s_…) or post id (p_…)"`
	All        bool    `json:"all,omitempty" jsonschema:"subjects only: include answered/rejected/superseded/archived posts"`
	PerSection int     `json:"per_section,omitempty" jsonschema:"subjects only: max posts per section (default 10)"`
	Budget     *string `json:"budget,omitempty" jsonschema:"subjects and projects only: brief (1000), standard (4000), deep (12000) or a decimal string (512-100000 estimated tokens at 3 UTF-8 bytes each)"`
}

type createSubjectIn struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind,omitempty" jsonschema:"topic (default) or project"`
	Description  string   `json:"description,omitempty" jsonschema:"one or two sentences"`
	Aliases      []string `json:"aliases,omitempty" jsonschema:"other names for the same thing"`
	Parents      []string `json:"parents,omitempty" jsonschema:"subject ids this is part_of (e.g. the project)"`
	DistinctFrom []string `json:"distinct_from,omitempty" jsonschema:"candidate ids from a duplicate error that you judged to be different things"`
}

type updateSubjectIn struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Kind          string   `json:"kind,omitempty" jsonschema:"topic or project"`
	Description   string   `json:"description,omitempty"`
	AddAliases    []string `json:"add_aliases,omitempty"`
	RemoveAliases []string `json:"remove_aliases,omitempty"`
	AddParents    []string `json:"add_parents,omitempty" jsonschema:"subject ids to become part_of"`
	RemoveParents []string `json:"remove_parents,omitempty"`
	MergeInto     string   `json:"merge_into,omitempty" jsonschema:"subject id to merge this subject into (moves posts, aliases, links; this subject is removed). Other fields are ignored."`
}

type createPostIn struct {
	Kind     string   `json:"kind" jsonschema:"idea, decision, conclusion, question, issue, or summary"`
	Title    string   `json:"title" jsonschema:"short, specific title (≤140 chars)"`
	Body     string   `json:"body,omitempty" jsonschema:"markdown; ≤250 words (summaries ≤400)"`
	Why      string   `json:"why,omitempty" jsonschema:"required for decision and conclusion: the reasoning"`
	Subjects []string `json:"subjects" jsonschema:"≥1 subject ids (or exact subject names/aliases)"`
}

type updatePostIn struct {
	ID             string   `json:"id"`
	Version        int      `json:"version" jsonschema:"the post's current version (from get_context); a stale version is refused"`
	Kind           string   `json:"kind,omitempty"`
	Title          string   `json:"title,omitempty"`
	Body           string   `json:"body,omitempty"`
	Why            string   `json:"why,omitempty"`
	Status         string   `json:"status,omitempty" jsonschema:"active, parked, answered, resolved, rejected, superseded, archived"`
	Reason         string   `json:"reason,omitempty" jsonschema:"required when setting rejected or superseded; recorded in the journal"`
	AddSubjects    []string `json:"add_subjects,omitempty" jsonschema:"attach to more subjects (e.g. reuse an idea in another project)"`
	RemoveSubjects []string `json:"remove_subjects,omitempty"`
}

type commentIn struct {
	PostID string `json:"post_id"`
	Body   string `json:"body" jsonschema:"≤100 words"`
}

type fileIn struct {
	File string `json:"file" jsonschema:"the file: its /api/files/… URL, <sha256>.<ext>, or the bare sha256"`
}

type linkIn struct {
	Src    string `json:"src" jsonschema:"source id"`
	Rel    string `json:"rel" jsonschema:"posts: relates_to, refines, contradicts, supersedes, answers; subjects: part_of, relates_to"`
	Dst    string `json:"dst" jsonschema:"target id"`
	Reason string `json:"reason,omitempty" jsonschema:"for supersedes: why the target is superseded"`
	Remove bool   `json:"remove,omitempty" jsonschema:"delete this link instead of creating it"`
}

// ---- handlers ----

func (t *tools) setFocus(ctx context.Context, a model.Author, in store.FocusInput) (string, error) {
	project := t.origin(a)
	if project == "" {
		return "", &store.Error{Code: store.CodeInvalid, Message: "call orient with a project before setting focus"}
	}
	if err := t.st.SetFocus(ctx, a, project, in); err != nil {
		return "", err
	}
	if in.Remove {
		return "Focus removed.", nil
	}
	return "Focus saved.", nil
}

func (t *tools) orient(ctx context.Context, a model.Author, in orientIn) (string, error) {
	o, err := t.st.Orient(ctx, a, in.Project)
	if err == nil && o.Project != nil && o.Project.Kind == model.SubjectProject {
		t.mu.Lock()
		t.project = o.Project.ID
		t.mu.Unlock()
		return o.Markdown() + "\n\n" + guide.Research + "\n", nil
	}
	return o.Markdown(), err
}

func (t *tools) search(ctx context.Context, a model.Author, in searchIn) (string, error) {
	f := store.PostFilter{Kind: in.Kind, Status: in.Status, Subject: in.Subject, Limit: in.Limit}
	if in.Author != "" {
		if model.TypeOf(in.Author) == model.TypeAuthor {
			f.AuthorID = in.Author
		} else {
			au, err := t.st.AuthorByName(ctx, in.Author)
			if err != nil {
				return "", err
			}
			f.AuthorID = au.ID
		}
	}
	var err error
	if f.Since, err = api.ParseSince(in.Since); err != nil {
		return "", err
	}
	hits, err := t.st.Search(ctx, in.Q, f)
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return "No results.", nil
	}
	var w strings.Builder
	for _, h := range hits {
		switch h.Type {
		case model.TypeSubject:
			fmt.Fprintf(&w, "- subject **%s** (%s, %s)", h.Title, h.ID, h.Kind)
		case model.TypeComment:
			fmt.Fprintf(&w, "- comment %s on **%s** (%s, %s/%s)", h.ID, h.Title, h.PostID, h.Kind, h.Status)
		default:
			fmt.Fprintf(&w, "- %s **%s** (%s, %s, %s)", h.Kind, h.Title, h.ID, h.Status, h.At.Format("2006-01-02"))
		}
		if h.Snippet != "" {
			fmt.Fprintf(&w, ": %s", h.Snippet)
		}
		w.WriteString("\n")
	}
	return w.String(), nil
}

func (t *tools) match(ctx context.Context, a model.Author, in matchIn) (string, error) {
	c, err := t.st.MatchSubjects(ctx, in.Name, 5)
	if err != nil {
		return "", err
	}
	if len(c) == 0 {
		return "No similar subjects. Safe to create.", nil
	}
	var w strings.Builder
	for _, x := range c {
		fmt.Fprintf(&w, "- %s (%s) score %.2f, %s", x.Name, x.ID, x.Score, x.Why)
		if x.Matched != x.Name {
			fmt.Fprintf(&w, " via %q", x.Matched)
		}
		w.WriteString("\n")
	}
	fmt.Fprintf(&w, "\nScores ≥%.1f are likely the same subject: reuse it (add an alias if needed).", store.StrongMatch)
	return w.String(), nil
}

func (t *tools) context(ctx context.Context, a model.Author, in contextIn) ([]mcp.Content, error) {
	if in.Budget != nil && model.TypeOf(in.ID) != model.TypeSubject {
		return nil, &store.Error{Code: store.CodeInvalid, Message: "budget requires a subject or project id"}
	}
	if in.FromOther && model.TypeOf(in.ID) != model.TypeSubject {
		return nil, &store.Error{Code: store.CodeInvalid, Message: "from_other requires a project"}
	}
	if in.Trail {
		if model.TypeOf(in.ID) != model.TypePost {
			return nil, &store.Error{Code: store.CodeInvalid, Message: "trail requires a post id"}
		}
		md, err := t.st.DecisionTrail(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return text(md), nil
	}
	switch model.TypeOf(in.ID) {
	case model.TypeSubject:
		since, err := api.ParseSince(in.Since)
		if err != nil {
			return nil, err
		}
		var budget store.ContextBudget
		if in.Budget != nil {
			budget, err = store.ParseContextBudget(*in.Budget)
			if err != nil {
				return nil, err
			}
		}
		b, err := t.st.ContextBundle(ctx, in.ID, store.ContextOptions{PerSection: in.PerSection, All: in.All, Since: since, FromOther: in.FromOther})
		if err != nil {
			return nil, err
		}
		md, err := b.WithBudget(budget)
		if err != nil {
			return nil, err
		}
		return text(md), nil
	case model.TypePost:
		md, err := t.st.PostContext(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		out := text(md)
		return append(out, t.attachments(ctx, in.ID)...), nil
	}
	return nil, &store.Error{Code: store.CodeInvalid, Message: "id must be a subject (s_…) or post (p_…) id"}
}

// maxInlineFiles caps how many attachments get_context on a post shows; the rest are listed.
const maxInlineFiles = 6

// attachments shows the files referenced by a post and its journal: a caption, then the image.
func (t *tools) attachments(ctx context.Context, postID string) []mcp.Content {
	p, err := t.st.GetPost(ctx, postID)
	if err != nil {
		return nil
	}
	texts := []string{p.Body, p.Why}
	if cs, err := t.st.Comments(ctx, postID, 0); err == nil {
		for _, c := range cs {
			texts = append(texts, c.Body)
		}
	}
	refs := files.Refs(texts...)
	if len(refs) == 0 {
		return nil
	}
	out := text(fmt.Sprintf("## Attachments (%d)", len(refs)))
	for i, r := range refs {
		label := r.Name
		if r.Alt != "" {
			label = fmt.Sprintf("%q (%s)", r.Alt, r.Name)
		}
		if i >= maxInlineFiles {
			out = append(out, &mcp.TextContent{Text: fmt.Sprintf("%d. %s: not shown here; use get_file to see it.", i+1, label)})
			continue
		}
		v, err := t.files.ForAgent(r.Name, r.Alt)
		if err != nil {
			out = append(out, &mcp.TextContent{Text: fmt.Sprintf("%d. %s: %s", i+1, label, files.NotFound)})
			continue
		}
		out = append(out, &mcp.TextContent{Text: fmt.Sprintf("%d. %s: %s", i+1, label, v.Note)})
		if v.Image != nil {
			out = append(out, &mcp.ImageContent{Data: v.Image, MIMEType: v.MIME})
		}
	}
	return out
}

func (t *tools) getFile(ctx context.Context, a model.Author, in fileIn) ([]mcp.Content, error) {
	name, err := t.files.Resolve(in.File)
	if err != nil {
		return nil, err
	}
	v, err := t.files.ForAgent(name, "")
	if err != nil {
		return nil, err
	}
	out := text(v.Note)
	if v.Image != nil {
		out = append(out, &mcp.ImageContent{Data: v.Image, MIMEType: v.MIME})
	}
	return out, nil
}

func (t *tools) createSubject(ctx context.Context, a model.Author, in createSubjectIn) (string, error) {
	sj, err := t.st.CreateSubject(ctx, a, store.CreateSubjectInput(in))
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Created subject %s (%s, %s).", sj.Name, sj.ID, sj.Kind)
	if sj.FlaggedDistinct {
		msg += " It is flagged for the user to review because it resembled an existing subject."
	}
	return msg, nil
}

func (t *tools) updateSubject(ctx context.Context, a model.Author, in updateSubjectIn) (string, error) {
	if in.MergeInto != "" {
		sj, err := t.st.MergeSubjects(ctx, a, in.ID, in.MergeInto)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Merged into %s (%s). Aliases now: %s.", sj.Name, sj.ID, strings.Join(sj.Aliases, ", ")), nil
	}
	up := store.UpdateSubjectInput{AddAliases: in.AddAliases, RemoveAliases: in.RemoveAliases, AddParents: in.AddParents, RemoveParents: in.RemoveParents}
	if in.Name != "" {
		up.Name = &in.Name
	}
	if in.Kind != "" {
		up.Kind = &in.Kind
	}
	if in.Description != "" {
		up.Description = &in.Description
	}
	sj, err := t.st.UpdateSubject(ctx, a, in.ID, up)
	if err != nil {
		return "", err
	}
	return asJSON(sj)
}

func (t *tools) createPost(ctx context.Context, a model.Author, in createPostIn) (string, error) {
	res, err := t.st.CreatePost(ctx, a, store.CreatePostInput{Kind: in.Kind, Title: in.Title, Body: in.Body, Why: in.Why,
		Subjects: in.Subjects, OriginProject: t.origin(a)})
	if err != nil {
		return "", err
	}
	var w strings.Builder
	fmt.Fprintf(&w, "Created %s %s (version %d).", res.Post.Kind, res.Post.ID, res.Post.Version)
	for _, warn := range res.Warnings {
		fmt.Fprintf(&w, "\nWarning: %s.", warn)
	}
	if len(res.Similar) > 0 {
		w.WriteString("\n\nSimilar existing posts. If one is the same idea, archive yours and comment there instead; if yours builds on one, link it with refines:\n")
		for _, s := range res.Similar {
			fmt.Fprintf(&w, "- %s **%s** (%s, %s) overlap %.2f\n", s.Kind, s.Title, s.ID, s.Status, s.Score)
		}
	}
	if researchKinds[res.Post.Kind] && t.origin(a) != "" {
		fmt.Fprintf(&w, "\n\nOther projects may have solved or tried this. Unless the work is routine, run discover_related with id=%s and record useful findings as a comment on %s.", res.Post.ID, res.Post.ID)
	}
	return w.String(), nil
}

// researchKinds are the post kinds whose creation prompts a cross-project check.
var researchKinds = map[string]bool{model.KindIssue: true, model.KindQuestion: true, model.KindDecision: true, model.KindIdea: true}

func (t *tools) updatePost(ctx context.Context, a model.Author, in updatePostIn) (string, error) {
	up := store.UpdatePostInput{Version: in.Version, AddSubjects: in.AddSubjects, RemoveSubjects: in.RemoveSubjects}
	opt := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	up.Kind, up.Title, up.Body, up.Why, up.Status, up.Reason = opt(in.Kind), opt(in.Title), opt(in.Body), opt(in.Why), opt(in.Status), opt(in.Reason)
	res, err := t.st.UpdatePost(ctx, a, in.ID, up)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Updated %s: now version %d, status %s.", res.Post.ID, res.Post.Version, res.Post.Status)
	for _, warn := range res.Warnings {
		msg += "\nWarning: " + warn + "."
	}
	return msg, nil
}

func (t *tools) addComment(ctx context.Context, a model.Author, in commentIn) (string, error) {
	res, err := t.st.AddCommentFrom(ctx, a, in.PostID, in.Body, false, t.origin(a))
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Added comment %s to %s.", res.Comment.ID, in.PostID)
	for _, warn := range res.Warnings {
		msg += "\nWarning: " + warn + "."
	}
	return msg, nil
}

func (t *tools) link(ctx context.Context, a model.Author, in linkIn) (string, error) {
	if in.Remove {
		if err := t.st.Unlink(ctx, in.Src, in.Rel, in.Dst); err != nil {
			return "", err
		}
		return "Link removed.", nil
	}
	if _, err := t.st.Link(ctx, a, store.LinkInput{Src: in.Src, Rel: in.Rel, Dst: in.Dst, Reason: in.Reason}); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Linked %s %s %s.", in.Src, in.Rel, in.Dst)
	switch in.Rel {
	case model.RelSupersedes:
		msg += " The target is now superseded."
	case model.RelAnswers:
		msg += " The target is now answered (question) or resolved (issue)."
	}
	return msg, nil
}
