package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mind/internal/guide"
	"mind/internal/model"
)

// Bundle is the ranked context for a subject, built for an agent's context window.
type Bundle struct {
	Focus          []Focus                    `json:"focus,omitempty"`
	Pins           []model.Post               `json:"pins,omitempty"`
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
	Closed         []model.Post               `json:"closed,omitempty"`
	Totals         map[string]int             `json:"totals"`
	FromOther      bool                       `json:"from_other,omitempty"`
	Origins        map[string]string          `json:"origins,omitempty"`
	Since          *time.Time                 `json:"since,omitempty"`
	Comments       map[string][]model.Comment `json:"recent_comments"`
	Hidden         int                        `json:"hidden_count"` // archived/superseded/rejected/answered posts left out
	Authors        map[string]string          `json:"authors"`      // id → name
}

// SubjectContext builds the bundle. perSection caps each list (default 10).
func (s *Store) SubjectContext(ctx context.Context, subjectID string, perSection int, includeAll bool) (Bundle, error) {
	return s.ContextBundle(ctx, subjectID, ContextOptions{PerSection: perSection, All: includeAll})
}

type ContextOptions struct {
	FromOther   bool
	PerSection  int
	All         bool
	SplitClosed bool
	NoComments  bool
	Since       time.Time
}

func (s *Store) ContextBundle(ctx context.Context, subjectID string, opts ContextOptions) (Bundle, error) {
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
	filter := PostFilter{Subject: subjectID}
	if !opts.Since.IsZero() {
		b.Since = &opts.Since
	}
	if opts.FromOther {
		if sj.Kind != model.SubjectProject {
			return b, errf(CodeInvalid, "from_other requires a project")
		}
		b.FromOther = true
		b.Origins = map[string]string{}
	}
	if b.Since != nil || b.FromOther {
		filter = PostFilter{Under: subjectID, Since: opts.Since}
		opts.SplitClosed = true
	}
	// Rank only IDs, keeping large bodies and journals out of the sort.
	section := "kind"
	if opts.SplitClosed || !opts.All {
		section = `CASE WHEN status IN ('active','parked') THEN kind ELSE 'closed' END`
	}
	base, args := postFilterSQL(`SELECT id, activity_at, `+section+` AS section FROM posts WHERE 1=1`, nil, filter, "")
	if b.FromOther {
		base += ` AND origin_project IN (SELECT id FROM subjects WHERE kind = 'project' AND id <> ?)`
		args = append(args, subjectID)
	} else if b.Since == nil {
		b.Focus, b.Pins, err = s.priorities(ctx, subjectID)
		if err != nil {
			return b, err
		}
		if len(b.Pins) > 0 {
			base += ` AND id NOT IN (` + validPins + `)`
			args = append(args, subjectID)
		}
	}
	rows, err := s.r.QueryContext(ctx, `WITH candidates AS (`+base+`),
		ranked AS (SELECT id, section, count(*) OVER (PARTITION BY section) AS total,
			row_number() OVER (PARTITION BY section ORDER BY activity_at DESC, id DESC) AS n FROM candidates)
		SELECT id, section, total FROM ranked WHERE n <= ?`, append(args, limitOr(opts.PerSection, 10))...)
	if err != nil {
		return b, err
	}
	b.Totals = map[string]int{}
	var ids []string
	for rows.Next() {
		var id, key string
		var total int
		if err := rows.Scan(&id, &key, &total); err != nil {
			rows.Close()
			return b, err
		}
		if key == "closed" && !opts.SplitClosed {
			b.Hidden = total
			continue
		}
		b.Totals[key] = total
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return b, err
	}
	posts, err := s.queryPosts(ctx, `SELECT `+postSelect+` FROM posts WHERE id IN (`+placeholders(len(ids))+`) ORDER BY activity_at DESC, id DESC`, anys(ids)...)
	if err != nil {
		return b, err
	}
	for _, p := range posts {
		live := p.Status == model.StatusActive || p.Status == model.StatusParked
		if !live && opts.SplitClosed {
			b.Closed = append(b.Closed, p)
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
		*list = append(*list, p)
	}
	if b.FromOther && len(ids) > 0 {
		origins, err := s.r.QueryContext(ctx, `SELECT id, name FROM subjects WHERE id IN (
			SELECT origin_project FROM posts WHERE id IN (`+placeholders(len(ids))+`))`, anys(ids)...)
		if err != nil {
			return b, err
		}
		defer origins.Close()
		for origins.Next() {
			var id, name string
			if err := origins.Scan(&id, &name); err != nil {
				return b, err
			}
			b.Origins[id] = name
		}
		if err := origins.Err(); err != nil {
			return b, err
		}
	}
	if b.Since == nil && !b.FromOther {
		if b.Contradictions, err = s.OpenContradictions(ctx, subjectID); err != nil {
			return b, err
		}
	}
	for _, p := range b.Pins {
		ids = append(ids, p.ID)
	}
	if !opts.NoComments && len(ids) > 0 {
		if err := s.bundleComments(ctx, ids, b.Comments); err != nil {
			return b, err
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

func (s *Store) bundleComments(ctx context.Context, ids []string, comments map[string][]model.Comment) error {
	rows, err := s.r.QueryContext(ctx, `SELECT `+commentCols+` FROM comments WHERE id IN (
		SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY post_id ORDER BY created_at DESC, id DESC) AS n
			FROM comments WHERE post_id IN (`+placeholders(len(ids))+`)) WHERE n <= 3
	) ORDER BY created_at, id`, anys(ids)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return err
		}
		comments[c.PostID] = append(comments[c.PostID], c)
	}
	return rows.Err()
}

func (b Bundle) writeHeading(w *strings.Builder) {
	sj := b.Subject
	fmt.Fprintf(w, "# %s (%s, %s)\n", sj.Name, sj.Kind, sj.ID)
	if b.FromOther {
		w.WriteString("Posts written from other projects and filed here or under sub-subjects.\n")
		if b.Since == nil && len(b.Totals) == 0 {
			w.WriteString("No matching posts.\n")
		}
	}
	if b.Since != nil {
		fmt.Fprintf(w, "Catch-up: posts active since %s, including sub-subjects (current status).\n", b.Since.UTC().Format(time.RFC3339))
		if len(b.Totals) == 0 {
			w.WriteString("No post activity in this period.\n")
		}
	}
}

func (b Bundle) writePost(w *strings.Builder, p model.Post) {
	writePostLine(w, p, b.Authors)
	if name, ok := b.Origins[p.OriginProject]; ok {
		fmt.Fprintf(w, "  - Written from project: %s (%s)\n", name, p.OriginProject)
	}
}

// Markdown renders the bundle compactly for an LLM.
func (b Bundle) Markdown() string {
	var w strings.Builder
	b.writeHeading(&w)
	sj := b.Subject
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
		key := posts[0].Kind
		if title == "Closed" {
			key = "closed"
		}
		if total := b.Totals[key]; title != "Shared pins" && total > len(posts) {
			title += fmt.Sprintf(" (%d of %d)", len(posts), total)
		}
		fmt.Fprintf(&w, "\n## %s\n", title)
		for _, p := range posts {
			b.writePost(&w, p)
			for _, c := range b.Comments[p.ID] {
				fmt.Fprintf(&w, "  - %s %s: %s\n", c.CreatedAt.Format("2006-01-02"), b.Authors[c.AuthorID], oneLine(c.Body, 200))
			}
		}
	}
	writeFocus(&w, b.Focus)
	section("Shared pins", b.Pins)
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
	section("Closed", b.Closed)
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

type TrailPost struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Why     string `json:"why,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Project string `json:"project,omitempty"`
}

type TrailLink struct {
	Src string `json:"src"`
	Rel string `json:"rel"`
	Dst string `json:"dst"`
}

type Trail struct {
	Posts     []TrailPost `json:"posts"`
	Links     []TrailLink `json:"links"`
	Truncated bool        `json:"truncated"`
}

// PostTrail follows explicit links in either direction, preserving each
// relationship's original direction even when multiple paths reach a post.
func (s *Store) PostTrail(ctx context.Context, id string) (Trail, error) {
	t := Trail{Links: []TrailLink{}}
	const maxLinks = 30
	rows, err := s.r.QueryContext(ctx, `WITH neighbors(id) AS (
		SELECT dst_id FROM links WHERE src_id = ? AND rel IN ('answers','refines','supersedes','contradicts')
		UNION SELECT src_id FROM links WHERE dst_id = ? AND rel IN ('answers','refines','supersedes','contradicts')
	)
	SELECT l.src_id, l.rel, l.dst_id
	FROM links l
	WHERE l.rel IN ('answers','refines','supersedes','contradicts')
	  AND (l.src_id IN neighbors OR l.dst_id IN neighbors)
	ORDER BY (l.src_id = ? OR l.dst_id = ?) DESC, l.created_at DESC, l.src_id, l.rel, l.dst_id
	LIMIT ?`, id, id, id, id, maxLinks+1)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	ids := []string{id}
	seen := map[string]bool{id: true}
	for n := 0; rows.Next(); n++ {
		if n == maxLinks {
			t.Truncated = true
			break
		}
		var src, rel, dst string
		if err := rows.Scan(&src, &rel, &dst); err != nil {
			return t, err
		}
		t.Links = append(t.Links, TrailLink{Src: src, Rel: rel, Dst: dst})
		for _, next := range []string{src, dst} {
			if !seen[next] {
				ids = append(ids, next)
				seen[next] = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return t, err
	}
	posts, err := s.r.QueryContext(ctx, `SELECT p.id, p.title, p.kind, p.status, p.why, p.reason, COALESCE(s.name,'')
		FROM posts p LEFT JOIN subjects s ON s.id = p.origin_project
		WHERE p.id IN (`+placeholders(len(ids))+`) ORDER BY (p.id = ?) DESC, p.created_at, p.id`, append(anys(ids), id)...)
	if err != nil {
		return t, err
	}
	defer posts.Close()
	for posts.Next() {
		var p TrailPost
		if err := posts.Scan(&p.ID, &p.Title, &p.Kind, &p.Status, &p.Why, &p.Reason, &p.Project); err != nil {
			return t, err
		}
		p.Why, p.Reason = oneLine(p.Why, 300), oneLine(p.Reason, 300)
		t.Posts = append(t.Posts, p)
	}
	if err := posts.Err(); err != nil {
		return t, err
	}
	if len(t.Posts) == 0 || t.Posts[0].ID != id {
		return t, notFound("post", id)
	}
	return t, nil
}

func (s *Store) DecisionTrail(ctx context.Context, id string) (string, error) {
	t, err := s.PostTrail(ctx, id)
	if err != nil {
		return "", err
	}
	var w strings.Builder
	fmt.Fprintf(&w, "# Decision trail: %s (%s)\n", t.Posts[0].Title, id)
	for _, l := range t.Links {
		fmt.Fprintf(&w, "- %s %s → %s\n", l.Src, l.Rel, l.Dst)
	}
	if t.Truncated {
		fmt.Fprintf(&w, "More links omitted after %d. Open a linked post to continue.\n", len(t.Links))
	}
	if len(t.Links) == 0 {
		w.WriteString("No decision links found.\n")
	}
	for _, p := range t.Posts {
		fmt.Fprintf(&w, "\n## %s (%s, %s, %s)\n", p.Title, p.ID, p.Kind, p.Status)
		if p.Project != "" {
			fmt.Fprintf(&w, "Written from project: %s\n", p.Project)
		}
		if p.Why != "" {
			fmt.Fprintf(&w, "Why: %s\n", p.Why)
		}
		if p.Reason != "" {
			fmt.Fprintf(&w, "Reason: %s\n", p.Reason)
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
	Focus          []Focus         `json:"focus,omitempty"`
	Pins           []model.Post    `json:"pins,omitempty"`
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
			if o.Focus, o.Pins, err = s.priorities(ctx, p.ID); err != nil {
				return o, err
			}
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
		writeFocus(&w, o.Focus)
		if len(o.Pins) > 0 {
			w.WriteString("\n## Shared pins\n")
			for _, p := range o.Pins {
				fmt.Fprintf(&w, "- %s (%s, %s, %s): %s\n", p.Title, p.ID, p.Kind, p.Status, oneLine(p.Body, 240))
				if p.Why != "" {
					fmt.Fprintf(&w, "  Why: %s\n", oneLine(p.Why, 160))
				}
			}
		}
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
