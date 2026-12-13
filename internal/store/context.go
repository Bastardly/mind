package store

import (
	"context"
	"fmt"
	"strings"

	"mind/internal/guide"
	"mind/internal/model"
)

// Bundle is the ranked context for a subject, built for an agent's context window.
type Bundle struct {
	Subject        model.Subject              `json:"subject"`
	Children       []model.Ref                `json:"children"`
	Related        []model.Ref                `json:"related"`
	External       []model.Post               `json:"external"` // outside facts that frame the subject, ranked first
	Decisions      []model.Post               `json:"decisions"`
	Contradictions []Contradiction            `json:"open_contradictions"`
	Issues         []model.Post               `json:"open_issues"`
	Conclusions    []model.Post               `json:"conclusions"`
	Questions      []model.Post               `json:"open_questions"`
	Ideas          []model.Post               `json:"ideas"`
	Summaries      []model.Post               `json:"summaries"`
	Comments       map[string][]model.Comment `json:"recent_comments"`
	Hidden         int                        `json:"hidden_count"` // archived/superseded/rejected/answered posts left out
	Authors        map[string]string          `json:"authors"`      // id → name
}

// SubjectContext builds the bundle. perSection caps each list (default 10).
func (s *Store) SubjectContext(ctx context.Context, subjectID string, perSection int, includeAll bool) (Bundle, error) {
	if perSection <= 0 {
		perSection = 10
	}
	sj, err := s.GetSubject(ctx, subjectID)
	if err != nil {
		return Bundle{}, err
	}
	b := Bundle{Subject: sj, Comments: map[string][]model.Comment{}, Authors: map[string]string{},
		External: []model.Post{}, Decisions: []model.Post{}, Issues: []model.Post{}, Conclusions: []model.Post{}, Questions: []model.Post{}, Ideas: []model.Post{}, Summaries: []model.Post{}}
	if b.Children, err = s.Children(ctx, subjectID); err != nil {
		return b, err
	}
	if b.Related, err = s.RelatedSubjects(ctx, subjectID); err != nil {
		return b, err
	}
	posts, err := s.ListPosts(ctx, PostFilter{Subject: subjectID, Limit: 1000})
	if err != nil {
		return b, err
	}
	for _, p := range posts {
		live := p.Status == model.StatusActive || p.Status == model.StatusParked
		if !live && !includeAll {
			b.Hidden++
			continue
		}
		var list *[]model.Post
		switch p.Kind {
		case model.KindExternal:
			list = &b.External
		case model.KindDecision:
			list = &b.Decisions
		case model.KindConclusion:
			list = &b.Conclusions
		case model.KindQuestion:
			list = &b.Questions
		case model.KindIssue:
			list = &b.Issues
		case model.KindIdea:
			list = &b.Ideas
		case model.KindSummary:
			list = &b.Summaries
		}
		if len(*list) < perSection {
			*list = append(*list, p)
		}
	}
	if b.Contradictions, err = s.OpenContradictions(ctx, subjectID); err != nil {
		return b, err
	}
	for _, list := range [][]model.Post{b.External, b.Decisions, b.Issues, b.Conclusions, b.Questions, b.Ideas, b.Summaries} {
		for _, p := range list {
			cs, err := s.Comments(ctx, p.ID, 3)
			if err != nil {
				return b, err
			}
			if len(cs) > 0 {
				b.Comments[p.ID] = cs
			}
		}
	}
	authors, err := s.ListAuthors(ctx)
	if err != nil {
		return b, err
	}
	for _, a := range authors {
		b.Authors[a.ID] = a.Name
	}
	return b, nil
}

// Markdown renders the bundle compactly for an LLM.
func (b Bundle) Markdown() string {
	var w strings.Builder
	sj := b.Subject
	fmt.Fprintf(&w, "# %s (%s, %s)\n", sj.Name, sj.Kind, sj.ID)
	if sj.Description != "" {
		fmt.Fprintf(&w, "%s\n", sj.Description)
	}
	if len(sj.Aliases) > 0 {
		fmt.Fprintf(&w, "Aliases: %s\n", strings.Join(sj.Aliases, ", "))
	}
	writeRefs(&w, "Part of", sj.Parents)
	writeRefs(&w, "Sub-subjects", b.Children)
	writeRefs(&w, "Related", b.Related)
	section := func(title string, posts []model.Post) {
		if len(posts) == 0 {
			return
		}
		fmt.Fprintf(&w, "\n## %s\n", title)
		for _, p := range posts {
			writePostLine(&w, p, b.Authors)
			for _, c := range b.Comments[p.ID] {
				fmt.Fprintf(&w, "  - %s %s: %s\n", c.CreatedAt.Format("2006-01-02"), b.Authors[c.AuthorID], oneLine(c.Body, 200))
			}
		}
	}
	section("External context", b.External)
	section("Decisions", b.Decisions)
	if len(b.Contradictions) > 0 {
		fmt.Fprintf(&w, "\n## Open contradictions\n")
		for _, c := range b.Contradictions {
			fmt.Fprintf(&w, "- %s \"%s\" ⟷ %s \"%s\"\n", c.A.ID, c.A.Title, c.B.ID, c.B.Title)
		}
	}
	section("Open issues", b.Issues)
	section("Conclusions", b.Conclusions)
	section("Open questions", b.Questions)
	section("Ideas", b.Ideas)
	section("Summaries", b.Summaries)
	if b.Hidden > 0 {
		fmt.Fprintf(&w, "\n(%d answered/resolved/rejected/superseded/archived posts hidden; use search with status to see them)\n", b.Hidden)
	}
	return w.String()
}

func writeRefs(w *strings.Builder, label string, refs []model.Ref) {
	if len(refs) == 0 {
		return
	}
	parts := make([]string, len(refs))
	for i, r := range refs {
		parts[i] = r.Title + " (" + r.ID + ")"
	}
	fmt.Fprintf(w, "%s: %s\n", label, strings.Join(parts, ", "))
}

func writePostLine(w *strings.Builder, p model.Post, authors map[string]string) {
	who := authors[p.AuthorID]
	if p.PostedAsUser && !p.Verbatim {
		who = "user (via " + who + ")"
	} else if p.PostedAsUser {
		who = "user"
	}
	status := ""
	if p.Status != model.StatusActive {
		status = " [" + p.Status + "]"
	}
	fmt.Fprintf(w, "- **%s**%s (%s, v%d, %s, %s)", p.Title, status, p.ID, p.Version, who, p.ActivityAt.Format("2006-01-02"))
	if p.Body != "" {
		fmt.Fprintf(w, ": %s", oneLine(p.Body, 400))
	}
	if p.Why != "" {
		fmt.Fprintf(w, " Why: %s", oneLine(p.Why, 300))
	}
	w.WriteString("\n")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// PostContext renders a single post with its full journal and links.
func (s *Store) PostContext(ctx context.Context, postID string) (string, error) {
	p, err := s.GetPost(ctx, postID)
	if err != nil {
		return "", err
	}
	authors := map[string]string{}
	as, _ := s.ListAuthors(ctx)
	for _, a := range as {
		authors[a.ID] = a.Name
	}
	var w strings.Builder
	fmt.Fprintf(&w, "# %s\n%s · %s · %s · version %d · by %s", p.Title, p.ID, p.Kind, p.Status, p.Version, authors[p.AuthorID])
	if p.PostedAsUser {
		fmt.Fprintf(&w, " (posted as user%s)", map[bool]string{true: ", verbatim", false: ", paraphrased"}[p.Verbatim])
	}
	fmt.Fprintf(&w, "\nSubjects: ")
	for i, r := range p.Subjects {
		if i > 0 {
			w.WriteString(", ")
		}
		fmt.Fprintf(&w, "%s (%s)", r.Title, r.ID)
	}
	if p.OriginProject != "" {
		fmt.Fprintf(&w, "\nWritten from project: %s (%s)", s.subjectName(ctx, p.OriginProject), p.OriginProject)
	}
	fmt.Fprintf(&w, "\n\n%s\n", p.Body)
	if p.Why != "" {
		fmt.Fprintf(&w, "\nWhy: %s\n", p.Why)
	}
	if p.Reason != "" {
		fmt.Fprintf(&w, "\nReason (%s): %s\n", p.Status, p.Reason)
	}
	links, err := s.LinksOf(ctx, postID)
	if err != nil {
		return "", err
	}
	if len(links) > 0 {
		w.WriteString("\n## Links\n")
		for _, l := range links {
			other, dir := l.DstID, "→"
			if l.DstID == postID {
				other, dir = l.SrcID, "←"
			}
			title := other
			if op, err := s.GetPost(ctx, other); err == nil {
				title = fmt.Sprintf("%s \"%s\" [%s]", other, op.Title, op.Status)
			}
			fmt.Fprintf(&w, "- %s %s %s\n", dir, l.Rel, title)
		}
	}
	cs, err := s.Comments(ctx, postID, 0)
	if err != nil {
		return "", err
	}
	if len(cs) > 0 {
		w.WriteString("\n## Journal\n")
		for _, c := range cs {
			from := ""
			if c.OriginProject != "" && c.OriginProject != p.OriginProject {
				from = ", from " + s.subjectName(ctx, c.OriginProject)
			}
			fmt.Fprintf(&w, "- %s %s (%s%s): %s\n", c.CreatedAt.Format("2006-01-02 15:04"), authors[c.AuthorID], c.ID, from, c.Body)
		}
	}
	return w.String(), nil
}

// subjectName returns a subject's name, or its id if it can't be read.
func (s *Store) subjectName(ctx context.Context, id string) string {
	var name string
	if err := s.r.QueryRowContext(ctx, `SELECT name FROM subjects WHERE id = ?`, id).Scan(&name); err != nil {
		return id
	}
	return name
}

// Orient is the compact start-of-session overview.
type Orient struct {
	You            model.Author    `json:"you"`
	Rules          []model.Rule    `json:"user_rules"`
	ProjectRules   []model.Rule    `json:"project_rules,omitempty"`
	ProjectSetup   []model.Rule    `json:"project_setup,omitempty"`
	Project        *model.Subject  `json:"project,omitempty"`
	ProjectParts   []model.Ref     `json:"project_subjects,omitempty"`
	Projects       []model.Subject `json:"projects"`
	ActiveSubjects []model.Subject `json:"recently_active_subjects"`
	OpenQuestions  []model.Post    `json:"open_questions"`
	OpenIssues     []model.Post    `json:"open_issues"`
	Contradictions int             `json:"open_contradictions"`
}

// Orient builds the start-of-session overview. project (an id, or an exact name/alias) scopes it
// to the current workspace; when empty, the agent's default project (if any) is used.
func (s *Store) Orient(ctx context.Context, me model.Author, project string) (Orient, error) {
	o := Orient{You: me}
	var err error
	if o.Rules, err = s.ListRules(ctx, ""); err != nil {
		return o, err
	}
	if project != "" {
		ids, err := s.resolveSubjects(ctx, s.r, []string{project})
		if err != nil {
			return o, err
		}
		project = ids[0]
	} else {
		project = me.ProjectID
	}
	if project != "" {
		if p, err := s.GetSubject(ctx, project); err == nil {
			o.Project = &p
			if o.ProjectParts, err = s.Children(ctx, p.ID); err != nil {
				return o, err
			}
			prs, err := s.ListRules(ctx, p.ID)
			if err != nil {
				return o, err
			}
			o.ProjectRules, o.ProjectSetup = splitRules(prs)
		}
	}
	if o.Projects, err = s.ListSubjects(ctx, SubjectFilter{Kind: model.SubjectProject, Limit: 20}); err != nil {
		return o, err
	}
	if o.ActiveSubjects, err = s.ListSubjects(ctx, SubjectFilter{Kind: model.SubjectTopic, Limit: 8}); err != nil {
		return o, err
	}
	f := PostFilter{Kind: model.KindQuestion, Status: model.StatusActive, Limit: 8}
	if o.Project != nil {
		f.Under = o.Project.ID // includes sub-subjects
	}
	if o.OpenQuestions, err = s.ListPosts(ctx, f); err != nil {
		return o, err
	}
	f.Kind = model.KindIssue
	if o.OpenIssues, err = s.ListPosts(ctx, f); err != nil {
		return o, err
	}
	cs, err := s.OpenContradictions(ctx, "")
	o.Contradictions = len(cs)
	return o, err
}

func (o Orient) Markdown() string {
	var w strings.Builder
	fmt.Fprintf(&w, "You are %s (%s).\n", o.You.Name, o.You.ID)
	if len(o.Rules) > 0 {
		w.WriteString("\n" + guide.UserRules(ruleBodies(o.Rules)) + "\n")
	}
	if o.Project != nil {
		w.WriteString(guide.ProjectRules(o.Project.Name, ruleBodies(o.ProjectRules), ruleBodies(o.ProjectSetup)))
		fmt.Fprintf(&w, "This workspace's project: **%s** (%s). Open questions and issues below are scoped to it and its sub-subjects.\n", o.Project.Name, o.Project.ID)
		writeRefs(&w, "Its sub-subjects (call get_context on the one you're working on)", o.ProjectParts)
	}
	list := func(title string, subs []model.Subject) {
		if len(subs) == 0 {
			return
		}
		fmt.Fprintf(&w, "\n%s:\n", title)
		for _, sj := range subs {
			fmt.Fprintf(&w, "- %s (%s, %d posts, active %s)\n", sj.Name, sj.ID, sj.TotalPosts, sj.ActivityAt.Format("2006-01-02"))
		}
	}
	list("Projects", o.Projects)
	list("Recently active subjects", o.ActiveSubjects)
	if len(o.OpenQuestions) > 0 {
		w.WriteString("\nOpen questions:\n")
		for _, p := range o.OpenQuestions {
			fmt.Fprintf(&w, "- %s (%s)\n", p.Title, p.ID)
		}
	}
	if len(o.OpenIssues) > 0 {
		w.WriteString("\nOpen issues:\n")
		for _, p := range o.OpenIssues {
			fmt.Fprintf(&w, "- %s (%s)\n", p.Title, p.ID)
		}
	}
	if o.Contradictions > 0 {
		fmt.Fprintf(&w, "\n%d open contradiction(s) in the mind; they show up in subject context.\n", o.Contradictions)
	}
	if len(o.Projects) == 0 && len(o.ActiveSubjects) == 0 {
		w.WriteString("\nThe mind is empty. Create subjects (kind=project for projects) as ideas come up.\n")
	}
	return w.String()
}

func ruleBodies(rs []model.Rule) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Body
	}
	return out
}

// Instructions is what an agent is told at the start of a session: the user's rules, then the guide.
func (s *Store) Instructions(ctx context.Context) string {
	rs, err := s.ListRules(ctx, "")
	if err != nil {
		return guide.Agent // never fail a session over the rules
	}
	return guide.WithRules(ruleBodies(rs))
}
