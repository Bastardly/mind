package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"mind/internal/config"
	"mind/internal/model"
)

func TestContextBudget(t *testing.T) {
	b := Bundle{
		Subject:   model.Subject{Name: "Project"},
		Decisions: []model.Post{{ID: "p_first", Title: "Keep this decision", Body: strings.Repeat("界", 300)}},
		Totals:    map[string]int{"idea": 20},
		Comments:  map[string][]model.Comment{"p_9": {{Body: "Dependent comment"}}},
	}
	for i := range 10 {
		b.Ideas = append(b.Ideas, model.Post{ID: fmt.Sprintf("p_%d", i), Title: "Candidate", Body: strings.Repeat("🌍", 300)})
	}
	for _, limit := range []ContextBudget{512, 1000, 4000, 12000} {
		md, err := b.WithBudget(limit)
		if err != nil || len(md) > 3*int(limit) || !utf8.ValidString(md) || !strings.Contains(md, "Keep this decision") {
			t.Fatalf("limit %d: %v, %q", limit, err, md)
		}
		want := fmt.Sprintf("Budget: ~%d/%d", (len(md)+2)/3, limit)
		if !strings.Contains(md, want) || !strings.Contains(md, fmt.Sprintf("Omitted: Ideas %d", 20-strings.Count(md, "Candidate"))) {
			t.Fatalf("incorrect report: %s", md)
		}
		if strings.Contains(md, "Dependent comment") != strings.Contains(md, "(p_9,") {
			t.Fatalf("comment without context or missing despite space: %s", md)
		}
	}
	if md, err := b.WithBudget(0); err != nil || md != b.Markdown() {
		t.Fatal("default context changed")
	}
}

type fixture struct {
	t     *testing.T
	s     *Store
	ctx   context.Context
	user  model.Author
	agent model.Author
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "mind.db"), config.Default().Limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{t: t, s: s, ctx: context.Background(), clock: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	s.now = func() time.Time { return f.clock }
	f.user, _, err = s.CreateAuthor(f.ctx, "user", "#ffffff", true, "")
	if err != nil {
		t.Fatal(err)
	}
	f.agent, _, err = s.CreateAuthor(f.ctx, "claude", "#ff9a3c", false, "")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) tick() { f.clock = f.clock.Add(time.Minute) }

func TestContextSectionLimits(t *testing.T) {
	f := newFixture(t)
	id := f.subject("Ranking").ID
	d := f.post("decision", "Keep this", id)
	open := f.post("issue", "Pending", id)
	f.tick()
	for i := range 200 {
		p := f.post("issue", fmt.Sprintf("Fixed %d", i), id)
		if _, err := f.s.UpdatePost(f.ctx, f.agent, p.ID, UpdatePostInput{Version: 1, Status: ptr(model.StatusResolved)}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := f.s.ContextBundle(f.ctx, id, ContextOptions{PerSection: 200, SplitClosed: true, NoComments: true})
	if err != nil || len(b.Issues) != 1 || b.Issues[0].ID != open.ID || len(b.Closed) != 200 {
		t.Fatalf("split: %v, totals %v", err, b.Totals)
	}
	for i := range 1000 {
		f.post("summary", fmt.Sprintf("Update %d", i), id)
	}
	b, err = f.s.SubjectContext(f.ctx, id, 10, false)
	if err != nil || len(b.Decisions) != 1 || b.Decisions[0].ID != d.ID || b.Hidden != 200 || !strings.Contains(b.Markdown(), "Summaries (10 of 1000)") {
		t.Fatalf("rank: %v, totals %v, hidden %d", err, b.Totals, b.Hidden)
	}
}

func TestFocusAttribution(t *testing.T) {
	f := newFixture(t)
	project, err := f.s.CreateSubject(f.ctx, f.user, CreateSubjectInput{Name: "Workspace", Kind: model.SubjectProject})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		title string
		by    model.Author
	}{{"Assets", f.agent}, {"Tools", f.user}} {
		topic, err := f.s.CreateSubject(f.ctx, f.user, CreateSubjectInput{Name: entry.title, Parents: []string{project.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.s.SetFocus(f.ctx, entry.by, project.ID, FocusInput{Subject: topic.ID}); err != nil {
			t.Fatal(err)
		}
	}
	o, err := f.s.Orient(f.ctx, f.agent, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.s.SubjectContext(f.ctx, project.ID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, md := range []string{o.Markdown(), b.Markdown()} {
		user := strings.Index(md, "Set by the user**: Tools")
		agent := strings.Index(md, "Set by agent "+f.agent.Name+"**: Assets")
		if user < 0 || agent <= user || !strings.Contains(md, "short read-only review") {
			t.Fatalf("missing or misordered focus guidance: %s", md)
		}
	}
}

func TestProjectPriorities(t *testing.T) {
	f := newFixture(t)
	create := func(name, kind string, parents ...string) string {
		s, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: name, Kind: kind, Parents: parents})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	project := create("Novel", "project")
	other := create("Game", "project")
	parent := create("Cast", "topic", project)
	child := create("Dialogue", "topic", parent, other)
	in := FocusInput{Subject: child, Objective: "Review voices", ReviewOn: f.clock.Format(time.DateOnly)}
	if err := f.s.SetFocus(f.ctx, f.agent, project, in); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetFocus(f.ctx, f.user, project, in); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetFocus(f.ctx, f.agent, project, FocusInput{Subject: child, Remove: true}); code(err) != CodeForbidden {
		t.Fatalf("agent removed user focus: %v", err)
	}
	if err := f.s.SetFocus(f.ctx, f.agent, other, FocusInput{Subject: parent}); code(err) != CodeInvalid {
		t.Fatalf("unrelated topic: %v", err)
	}
	p := f.post("decision", "Voice guide", child)
	if err := f.s.SetPin(f.ctx, f.user, project, p.ID, true); err != nil {
		t.Fatal(err)
	}
	o, err := f.s.Orient(f.ctx, f.agent, project)
	if err != nil || len(o.Focus) != 1 || !o.Focus[0].Due || len(o.Pins) != 1 || !strings.Contains(o.Markdown(), "Review voices") {
		t.Fatalf("startup: %v, %s", err, o.Markdown())
	}
	o, err = f.s.Orient(f.ctx, f.agent, other)
	if err != nil || len(o.Focus)+len(o.Pins) != 0 {
		t.Fatalf("shared topic leaked project priorities: %v", err)
	}
	if err := f.s.SetPin(f.ctx, f.user, child, p.ID, true); err != nil {
		t.Fatal(err)
	}
	second := f.post("decision", "Dialect", child)
	b, err := f.s.SubjectContext(f.ctx, child, 1, false)
	if err != nil || len(b.Decisions) != 1 || b.Decisions[0].ID != second.ID || b.Totals["decision"] != 1 || len(b.Pins) != 1 {
		t.Fatalf("pin consumed regular slot: %v, %s", err, b.Markdown())
	}
	if err := f.s.Unlink(f.ctx, child, "part_of", parent); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: child, Rel: "part_of", Dst: parent}); err != nil {
		t.Fatal(err)
	}
	o, err = f.s.Orient(f.ctx, f.agent, project)
	if err != nil || len(o.Focus)+len(o.Pins) != 0 {
		t.Fatalf("reattached topic restored old priorities: %v", err)
	}
	if err := f.s.SetFocus(f.ctx, f.agent, project, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdatePost(f.ctx, f.user, p.ID, UpdatePostInput{Version: 1, Status: ptr(model.StatusArchived)}); err != nil {
		t.Fatal(err)
	}
	g, err := f.s.Graph(f.ctx)
	if err != nil || len(g.Pins) != 0 || len(g.Focus) != 1 {
		t.Fatalf("archiving: %v, pins %v, focus %v", err, g.Pins, g.Focus)
	}
}

func TestPriorityLimits(t *testing.T) {
	f := newFixture(t)
	project, err := f.s.CreateSubject(f.ctx, f.user, CreateSubjectInput{Name: "Workshop", Kind: "project"})
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"Tools", "Materials", "Assembly", "Packaging", "Shipping", "Orders"} {
		s, err := f.s.CreateSubject(f.ctx, f.user, CreateSubjectInput{Name: name, Parents: []string{project.ID}})
		if err != nil {
			t.Fatal(err)
		}
		p := f.post("idea", name, s.ID)
		for _, err := range []error{
			f.s.SetFocus(f.ctx, f.agent, project.ID, FocusInput{Subject: s.ID}),
			f.s.SetPin(f.ctx, f.user, project.ID, p.ID, true),
		} {
			if (i < 5 && err != nil) || (i == 5 && code(err) != CodeConflict) {
				t.Fatalf("priority %d: %v", i+1, err)
			}
		}
	}
}

func TestContextFromOtherProjects(t *testing.T) {
	f := newFixture(t)
	create := func(in CreateSubjectInput) string {
		s, err := f.s.CreateSubject(f.ctx, f.agent, in)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	root := create(CreateSubjectInput{Name: "Workshop", Kind: model.SubjectProject})
	other := create(CreateSubjectInput{Name: "Garden", Kind: model.SubjectProject})
	child := create(CreateSubjectInput{Name: "Tools", Parents: []string{root}})
	post := func(topic, origin, title string) {
		_, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: "idea", Title: title, Subjects: []string{topic}, OriginProject: origin})
		if err != nil {
			t.Fatal(err)
		}
	}
	post(child, other, "Imported")
	f.tick()
	post(child, root, "Local")
	post(root, "", "Unknown")
	post(other, other, "Unrelated")
	opts := ContextOptions{FromOther: true, PerSection: 1}
	b, err := f.s.ContextBundle(f.ctx, root, opts)
	if err != nil || b.Totals["idea"] != 1 || len(b.Ideas) != 1 || b.Ideas[0].Title != "Imported" ||
		!strings.Contains(b.Markdown(), "Written from project: Garden ("+other+")") {
		t.Fatalf("cross-project: %v\n%s", err, b.Markdown())
	}
	opts.Since = f.clock
	if b, err := f.s.ContextBundle(f.ctx, root, opts); err != nil || len(b.Totals) != 0 {
		t.Fatalf("since: %v, %v", err, b.Totals)
	}
	if _, err := f.s.ContextBundle(f.ctx, child, opts); code(err) != CodeInvalid {
		t.Fatalf("topic: %v", err)
	}
}

func TestContextCatchUp(t *testing.T) {
	f := newFixture(t)
	root := f.subject("Workshop")
	child, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Tools", Parents: []string{root.ID}})
	if err != nil {
		t.Fatal(err)
	}
	f.post("idea", "Old", root.ID)
	p := f.post("idea", "Revisited", child.ID)
	f.tick()
	since := f.clock
	f.post("idea", "Elsewhere", f.subject("Garden").ID)
	f.post("question", "Shared", child.ID, root.ID)
	for _, body := range []string{"first", "second", "third", "fourth"} {
		if _, err := f.s.AddComment(f.ctx, f.agent, p.ID, body, false); err != nil {
			t.Fatal(err)
		}
		f.tick()
	}
	b, err := f.s.ContextBundle(f.ctx, root.ID, ContextOptions{Since: since})
	cs := b.Comments[p.ID]
	if err != nil || len(b.Ideas) != 1 || b.Ideas[0].ID != p.ID || b.Totals["question"] != 1 || len(cs) != 3 || cs[0].Body != "second" || cs[2].Body != "fourth" {
		t.Fatalf("catch-up: %v, %s", err, b.Markdown())
	}
}

func (f *fixture) subject(name string, aliases ...string) model.Subject {
	f.t.Helper()
	sj, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: name, Aliases: aliases})
	if err != nil {
		f.t.Fatalf("create subject %q: %v", name, err)
	}
	return sj
}

func (f *fixture) post(kind, title string, subjects ...string) model.Post {
	f.t.Helper()
	in := CreatePostInput{Kind: kind, Title: title, Subjects: subjects}
	if needsWhy(kind) {
		in.Why = "because"
	}
	res, err := f.s.CreatePost(f.ctx, f.agent, in)
	if err != nil {
		f.t.Fatalf("create post %q: %v", title, err)
	}
	return res.Post
}

func code(err error) string {
	if e, ok := AsError(err); ok {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestSubjectMatching(t *testing.T) {
	f := newFixture(t)
	cat := f.subject("Cat", "feline")
	f.subject("Character generation")

	cases := []struct {
		name     string
		wantTop  string
		blocking bool
	}{
		{"cats", cat.ID, true},
		{"Feline", cat.ID, true},
		{"Garfield the cat", cat.ID, false},
		{"Charcter generation", "", true},
	}
	for _, c := range cases {
		cands, err := f.s.MatchSubjects(f.ctx, c.name, 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(cands) == 0 {
			t.Fatalf("%q: no candidates", c.name)
		}
		if c.wantTop != "" && cands[0].ID != c.wantTop {
			t.Errorf("%q: top = %s, want %s", c.name, cands[0].Name, c.wantTop)
		}
		if got := cands[0].Score >= StrongMatch; got != c.blocking {
			t.Errorf("%q: top score %.2f (%s), blocking=%v want %v", c.name, cands[0].Score, cands[0].Why, got, c.blocking)
		}
	}
	// Unrelated names get no strong candidates.
	cands, _ := f.s.MatchSubjects(f.ctx, "Quantum physics", 5)
	for _, c := range cands {
		if c.Score >= StrongMatch {
			t.Errorf("unrelated match %+v", c)
		}
	}
}

func TestDuplicateSubjectAndDistinctFrom(t *testing.T) {
	f := newFixture(t)
	cg := f.subject("Character generation")

	_, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "cats"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Cat"})
	if code(err) != CodeDuplicate {
		t.Fatalf("plural duplicate: got %v", err)
	}
	// Exact-ish matches can't be overridden.
	_, err = f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Cat", DistinctFrom: nil})
	if code(err) != CodeDuplicate {
		t.Fatalf("want duplicate, got %v", err)
	}
	_, err = f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Charcter generations"})
	if code(err) != CodeDuplicate {
		t.Fatalf("typo duplicate: got %v", err)
	}
	e, _ := AsError(err)
	if d := e.Details.(DuplicateDetails); len(d.Candidates) == 0 || d.Candidates[0].ID != cg.ID {
		t.Fatalf("candidates = %+v", d.Candidates)
	}
	sj, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Character regeneration", DistinctFrom: []string{cg.ID}})
	if err != nil {
		t.Fatalf("distinct_from should allow: %v", err)
	}
	if !sj.FlaggedDistinct {
		t.Error("forced subject should be flagged")
	}
}

func TestPartOfCycles(t *testing.T) {
	f := newFixture(t)
	game := f.subject("Soltgame")
	chars := f.subject("Character generation")
	npcs := f.subject("NPCs")
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: chars.ID, Rel: model.RelPartOf, Dst: game.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: npcs.ID, Rel: model.RelPartOf, Dst: chars.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: game.ID, Rel: model.RelPartOf, Dst: npcs.ID}); code(err) != CodeInvalid {
		t.Fatalf("cycle: got %v", err)
	}
	got, _ := f.s.GetSubject(f.ctx, npcs.ID)
	if len(got.Parents) != 1 || got.Parents[0].ID != chars.ID {
		t.Fatalf("parents = %+v", got.Parents)
	}
	kids, _ := f.s.Children(f.ctx, game.ID)
	if len(kids) != 1 || kids[0].ID != chars.ID {
		t.Fatalf("children = %+v", kids)
	}
}

func TestLinkTypeRules(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Cat")
	p := f.post(model.KindIdea, "Cats rule", sj.ID)
	q := f.post(model.KindIdea, "Dogs rule", sj.ID)
	for _, in := range []LinkInput{
		{Src: p.ID, Rel: model.RelPartOf, Dst: q.ID},
		{Src: p.ID, Rel: model.RelRelatesTo, Dst: sj.ID},
		{Src: sj.ID, Rel: model.RelSupersedes, Dst: sj.ID},
		{Src: p.ID, Rel: model.RelAnswers, Dst: q.ID}, // q isn't a question
		{Src: p.ID, Rel: model.RelRefines, Dst: p.ID},
	} {
		if _, err := f.s.Link(f.ctx, f.agent, in); code(err) != CodeInvalid {
			t.Errorf("%+v: got %v", in, err)
		}
	}
}

func TestSupersedesAnswersAndContradictions(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Combat")
	a := f.post(model.KindIdea, "Turn based combat", sj.ID)
	b := f.post(model.KindIdea, "Real time combat", sj.ID)
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: a.ID, Rel: model.RelContradicts, Dst: b.ID}); err != nil {
		t.Fatal(err)
	}
	open, _ := f.s.OpenContradictions(f.ctx, sj.ID)
	if len(open) != 1 {
		t.Fatalf("open = %d", len(open))
	}
	d := f.post(model.KindDecision, "Go turn based", sj.ID)
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: d.ID, Rel: model.RelSupersedes, Dst: b.ID, Reason: "decided on turn based"}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.GetPost(f.ctx, b.ID)
	if got.Status != model.StatusSuperseded || got.Reason != "decided on turn based" || got.Version != 2 {
		t.Fatalf("superseded post = %+v", got)
	}
	if open, _ := f.s.OpenContradictions(f.ctx, sj.ID); len(open) != 0 {
		t.Fatalf("contradiction should be resolved, open=%d", len(open))
	}
	cs, _ := f.s.Comments(f.ctx, b.ID, 0)
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "superseded") {
		t.Fatalf("journal = %+v", cs)
	}

	q := f.post(model.KindQuestion, "How many classes?", sj.ID)
	ans := f.post(model.KindDecision, "Four classes", sj.ID)
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: ans.ID, Rel: model.RelAnswers, Dst: q.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.GetPost(f.ctx, q.ID); got.Status != model.StatusAnswered {
		t.Fatalf("question status = %s", got.Status)
	}
}

func TestPostRules(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Cat")
	_, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: "note", Title: "x", Subjects: []string{sj.ID}})
	if code(err) != CodeInvalid {
		t.Errorf("bad kind: %v", err)
	}
	_, err = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "x"})
	if code(err) != CodeInvalid {
		t.Errorf("no subject: %v", err)
	}
	_, err = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindDecision, Title: "x", Subjects: []string{sj.ID}})
	if code(err) != CodeInvalid {
		t.Errorf("decision without why: %v", err)
	}
	_, err = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "x", Subjects: []string{"Dogs"}})
	if code(err) != CodeNotFound {
		t.Errorf("unknown subject: %v", err)
	}
	// Subjects resolve by name and alias too.
	f.s.UpdateSubject(f.ctx, f.agent, sj.ID, UpdateSubjectInput{AddAliases: []string{"feline"}})
	res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "x", Subjects: []string{"Felines"}})
	if code(err) != CodeNotFound {
		// "Felines" isn't an exact alias; only exact names resolve.
		t.Errorf("plural alias should not resolve implicitly: %v %+v", err, res)
	}
	res, err = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "x", Subjects: []string{"feline"}})
	if err != nil || res.Post.Subjects[0].ID != sj.ID {
		t.Errorf("alias resolve: %v", err)
	}

	p := f.post(model.KindIdea, "Cats", sj.ID)
	_, err = f.s.UpdatePost(f.ctx, f.agent, p.ID, UpdatePostInput{Version: p.Version, Status: ptr(model.StatusRejected)})
	if code(err) != CodeInvalid {
		t.Errorf("reject without reason: %v", err)
	}
	_, err = f.s.UpdatePost(f.ctx, f.agent, p.ID, UpdatePostInput{Version: p.Version, RemoveSubjects: []string{sj.ID}})
	if code(err) != CodeInvalid {
		t.Errorf("removing last subject: %v", err)
	}
	upd, err := f.s.UpdatePost(f.ctx, f.agent, p.ID, UpdatePostInput{Version: p.Version, Status: ptr(model.StatusRejected), Reason: ptr("too fluffy")})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Post.Version != 2 {
		t.Errorf("version = %d", upd.Post.Version)
	}
	revs, _ := f.s.Revisions(f.ctx, p.ID)
	if len(revs) != 2 || revs[0].Status != model.StatusRejected {
		t.Errorf("revisions = %+v", revs)
	}
	cs, _ := f.s.Comments(f.ctx, p.ID, 0)
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "too fluffy") {
		t.Errorf("reason should be journaled: %+v", cs)
	}
	// Stale version.
	_, err = f.s.UpdatePost(f.ctx, f.user, p.ID, UpdatePostInput{Version: 1, Title: ptr("Dogs")})
	if code(err) != CodeVersion {
		t.Errorf("stale version: %v", err)
	}
	// Agents can't delete.
	if err := f.s.DeletePost(f.ctx, f.agent, p.ID); code(err) != CodeForbidden {
		t.Errorf("agent delete: %v", err)
	}
	if err := f.s.DeletePost(f.ctx, f.user, p.ID); err != nil {
		t.Errorf("user delete: %v", err)
	}
}

func TestWordLimits(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Cat")
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "t", Body: words(300), Subjects: []string{sj.ID}})
	if err != nil || len(res.Warnings) != 1 {
		t.Fatalf("soft limit: %v %v", err, res.Warnings)
	}
	_, err = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "t", Body: words(600), Subjects: []string{sj.ID}})
	if code(err) != CodeTooLong {
		t.Fatalf("hard limit: %v", err)
	}
	if _, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindSummary, Title: "t", Body: words(600), Subjects: []string{sj.ID}}); err != nil {
		t.Fatalf("summary allows 600: %v", err)
	}
	// why is not counted
	if res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindDecision, Title: "t", Why: words(400), Subjects: []string{sj.ID}}); err != nil || len(res.Warnings) != 0 {
		t.Fatalf("why counted: %v %v", err, res.Warnings)
	}
	if _, err := f.s.AddComment(f.ctx, f.agent, res.Post.ID, words(201), false); code(err) != CodeTooLong {
		t.Fatalf("comment hard limit: %v", err)
	}
	cr, err := f.s.AddComment(f.ctx, f.agent, res.Post.ID, words(150), false)
	if err != nil || len(cr.Warnings) != 1 {
		t.Fatalf("comment soft limit: %v %v", err, cr.Warnings)
	}
}

func TestSimilarWarning(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	other := f.subject("Cooking")
	first := f.post(model.KindIdea, "Procedural dungeon generation with handcrafted rooms", sj.ID)
	f.post(model.KindIdea, "Procedural dungeon generation recipes", other.ID) // different subject: ignored
	res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "Handcrafted rooms in procedural dungeons", Subjects: []string{sj.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Similar) != 1 || res.Similar[0].ID != first.ID {
		t.Fatalf("similar = %+v", res.Similar)
	}
	res, _ = f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "Pixel art palette limits", Subjects: []string{sj.ID}})
	if len(res.Similar) != 0 {
		t.Fatalf("unrelated similar = %+v", res.Similar)
	}
}

func TestPromoteComment(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	sj2 := f.subject("Economy")
	p := f.post(model.KindIdea, "Trading", sj.ID, sj2.ID)
	cr, err := f.s.AddComment(f.ctx, f.user, p.ID, "Let's only allow barter, no coins.", false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.s.PromoteComment(f.ctx, f.agent, cr.Comment.ID, PromoteInput{Kind: model.KindDecision, Title: "Barter only", Why: "simpler economy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Post.Subjects) != 2 || res.Post.PostedAsUser { // promoted by an agent, so it is the agent's post
		t.Fatalf("promoted = %+v", res.Post)
	}
	links, _ := f.s.LinksOf(f.ctx, res.Post.ID)
	if len(links) != 1 || links[0].Rel != model.RelRefines || links[0].DstID != p.ID {
		t.Fatalf("links = %+v", links)
	}
	cs, _ := f.s.Comments(f.ctx, p.ID, 0)
	if cs[0].PromotedTo != res.Post.ID {
		t.Fatalf("back-reference missing")
	}
	if _, err := f.s.PromoteComment(f.ctx, f.agent, cr.Comment.ID, PromoteInput{Kind: model.KindIdea, Title: "again"}); code(err) != CodeConflict {
		t.Fatalf("double promote: %v", err)
	}
}

func TestActivityOnlyOnWrites(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Cat")
	p := f.post(model.KindIdea, "Cats", sj.ID)
	created := p.ActivityAt
	f.tick()
	f.s.SubjectContext(f.ctx, sj.ID, 10, false)
	f.s.PostContext(f.ctx, p.ID)
	f.s.Search(f.ctx, "cats", PostFilter{})
	if got, _ := f.s.GetPost(f.ctx, p.ID); !got.ActivityAt.Equal(created) {
		t.Fatalf("read bumped activity: %v → %v", created, got.ActivityAt)
	}
	f.tick()
	f.s.AddComment(f.ctx, f.agent, p.ID, "still true", false)
	got, _ := f.s.GetPost(f.ctx, p.ID)
	if !got.ActivityAt.Equal(f.clock) {
		t.Fatalf("comment didn't bump: %v", got.ActivityAt)
	}
	if got.Version != 1 {
		t.Fatalf("comment changed version")
	}
	if s, _ := f.s.GetSubject(f.ctx, sj.ID); !s.ActivityAt.Equal(f.clock) {
		t.Fatalf("subject not bumped")
	}
}

func TestMergeSubjects(t *testing.T) {
	f := newFixture(t)
	cat := f.subject("Cat")
	kitty := f.subject("Kitties", "kitten")
	game := f.subject("Pets")
	f.s.Link(f.ctx, f.agent, LinkInput{Src: kitty.ID, Rel: model.RelPartOf, Dst: game.ID})
	p := f.post(model.KindIdea, "Kittens are cute", kitty.ID)
	got, err := f.s.MergeSubjects(f.ctx, f.agent, kitty.ID, cat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !model.Contains(got.Aliases, "Kitties") || !model.Contains(got.Aliases, "kitten") {
		t.Errorf("aliases = %v", got.Aliases)
	}
	if len(got.Parents) != 1 || got.Parents[0].ID != game.ID {
		t.Errorf("parents = %+v", got.Parents)
	}
	pp, _ := f.s.GetPost(f.ctx, p.ID)
	if len(pp.Subjects) != 1 || pp.Subjects[0].ID != cat.ID {
		t.Errorf("post subjects = %+v", pp.Subjects)
	}
	if _, err := f.s.GetSubject(f.ctx, kitty.ID); code(err) != CodeNotFound {
		t.Errorf("source should be gone")
	}
}

func TestDeleteSubjectOrphans(t *testing.T) {
	f := newFixture(t)
	a := f.subject("A subject")
	b := f.subject("Other thing")
	f.post(model.KindIdea, "only in a", a.ID)
	if err := f.s.DeleteSubject(f.ctx, f.user, a.ID); code(err) != CodeConflict {
		t.Fatalf("orphan delete: %v", err)
	}
	if err := f.s.DeleteSubject(f.ctx, f.user, b.ID); err != nil {
		t.Fatal(err)
	}
}

func TestContextBundleRanking(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	f.post(model.KindIdea, "Pixel art", sj.ID)
	d := f.post(model.KindDecision, "Use Godot", sj.ID)
	f.post(model.KindQuestion, "Multiplayer?", sj.ID)
	old := f.post(model.KindIdea, "Use Unity", sj.ID)
	f.s.Link(f.ctx, f.agent, LinkInput{Src: d.ID, Rel: model.RelSupersedes, Dst: old.ID})
	f.s.AddComment(f.ctx, f.agent, d.ID, "Godot 4.3 specifically", false)
	b, err := f.s.SubjectContext(f.ctx, sj.ID, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Decisions) != 1 || len(b.Ideas) != 1 || len(b.Questions) != 1 || b.Hidden != 1 {
		t.Fatalf("bundle = %+v", b)
	}
	md := b.Markdown()
	if strings.Index(md, "## Decisions") > strings.Index(md, "## Ideas") || !strings.Contains(md, "Godot 4.3") || strings.Contains(md, "Use Unity") {
		t.Fatalf("markdown:\n%s", md)
	}
}

func TestMigrationsAndBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mind.db")
	s, err := Open(path, config.Default().Limits)
	if err != nil {
		t.Fatal(err)
	}
	var v int
	s.r.QueryRow("PRAGMA user_version").Scan(&v)
	if v != 9 {
		t.Fatalf("user_version = %d", v)
	}
	s.Close()
	// Re-opening is idempotent.
	s, err = Open(path, config.Default().Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	clock := time.Now()
	s.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	bdir := filepath.Join(dir, "backups")
	for i := 0; i < 4; i++ {
		if _, err := s.Backup(context.Background(), bdir, 2); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(bdir)
	if len(entries) != 2 {
		t.Fatalf("kept %d backups", len(entries))
	}
}

func TestTokens(t *testing.T) {
	f := newFixture(t)
	a, tok, err := f.s.CreateAuthor(f.ctx, "local", "#22cc66", false, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.s.AuthorByToken(f.ctx, tok)
	if err != nil || got.ID != a.ID {
		t.Fatalf("lookup: %v", err)
	}
	if _, err := f.s.AuthorByToken(f.ctx, "mind_nope"); code(err) != CodeUnauthorized {
		t.Fatalf("bad token: %v", err)
	}
	f.s.RevokeAuthor(f.ctx, "local")
	if _, err := f.s.AuthorByToken(f.ctx, tok); code(err) != CodeUnauthorized {
		t.Fatalf("revoked token: %v", err)
	}
}

func TestDiscoveryJournalRanking(t *testing.T) {
	seed := "orchid import timeout"
	for i := range 30 {
		seed += fmt.Sprintf(" term%d", i)
	}
	terms := discoveryTerms(seed, []model.Comment{
		{Body: "orchid import timeout diagnosis"},
		{Body: "import outdated"},
		{Body: "import newer"},
		{Body: "socket failure"},
		{Body: "Status: active → resolved."},
	})
	got := strings.Join(terms, " ")
	if len(terms) != 24 || !strings.Contains(got, "diagnosis") || !strings.Contains(got, "newer") ||
		!strings.Contains(got, "socket") || strings.Contains(got, "outdated") || strings.Contains(got, "resolved") {
		t.Fatalf("unexpected discovery terms: %s", got)
	}
}

func TestDiscoveryTermsSkipFiller(t *testing.T) {
	got := strings.Join(discoveryTerms("If the economy runs two days, then day debt goes up after a new tick", nil), " ")
	if want := `"economy" "runs" "days" "debt" "tick"`; got != want {
		t.Fatalf("terms = %s, want %s", got, want)
	}
}

func TestDiscoveryRanking(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	day := func(n int) int64 { return now.AddDate(0, 0, -n).UnixMilli() }
	leads := []discoveryLead{
		// A rare word gives the best BM25, but it is the only word in common.
		{id: "p_coincidence", status: "active", bm25: -9, activity: day(1), matched: []string{"research"}},
		{id: "p_old_fix", status: "resolved", bm25: -6, activity: day(720), matched: []string{"pause", "dialog", "closed", "stuck"}},
		{id: "p_new_fix", status: "resolved", bm25: -6, activity: day(5), matched: []string{"pause", "dialog", "closed", "stuck"}},
		{id: "p_new_open", status: "active", bm25: -6, activity: day(5), matched: []string{"pause", "dialog", "closed", "stuck"}},
	}
	rankLeads(leads, now)
	var got []string
	for _, l := range leads {
		got = append(got, l.id)
	}
	if want := "p_new_fix p_new_open p_old_fix p_coincidence"; strings.Join(got, " ") != want {
		t.Fatalf("ranking = %s, want %s", strings.Join(got, " "), want)
	}
	for budget, want := range map[ContextBudget]int{512: 3, 1000: 3, 4000: 10, 12000: 25, 100000: 25} {
		if got := discoveryLimit(budget); got != want {
			t.Errorf("discoveryLimit(%d) = %d, want %d", budget, got, want)
		}
	}
}

func TestSearch(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	p := f.post(model.KindIdea, "Procedural dungeons", sj.ID)
	f.s.AddComment(f.ctx, f.agent, p.ID, "Use wave function collapse", false)
	hits, err := f.s.Search(f.ctx, "wave funct", PostFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Type != model.TypeComment || hits[0].PostID != p.ID {
		t.Fatalf("hits = %+v", hits)
	}
	hits, _ = f.s.Search(f.ctx, "solt", PostFilter{})
	if len(hits) == 0 || hits[0].Type != model.TypeSubject {
		t.Fatalf("subject hits = %+v", hits)
	}
	// FTS syntax in input must not error.
	if _, err := f.s.Search(f.ctx, `"unbalanced AND (`, PostFilter{}); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestProjectRollup(t *testing.T) {
	f := newFixture(t)
	game, _ := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Soltgame", Kind: model.SubjectProject})
	chars, _ := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Character generation", Parents: []string{game.ID}})
	f.tick()
	f.post(model.KindIdea, "Family trees", chars.ID)
	g, _ := f.s.GetSubject(f.ctx, game.ID)
	if g.PostCount != 0 || g.TotalPosts != 1 {
		t.Fatalf("counts = %d/%d", g.PostCount, g.TotalPosts)
	}
	if !g.ActivityAt.Equal(f.clock) {
		t.Fatalf("project activity not bumped by sub-subject post")
	}
}

func TestIssues(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	issue := f.post(model.KindIssue, "Save files corrupt on quit", sj.ID)
	o, _ := f.s.Orient(f.ctx, f.agent, "")
	if len(o.OpenIssues) != 1 || !strings.Contains(o.Markdown(), "Open issues") {
		t.Fatalf("orient: %+v", o.OpenIssues)
	}
	b, _ := f.s.SubjectContext(f.ctx, sj.ID, 10, false)
	if len(b.Issues) != 1 || !strings.Contains(b.Markdown(), "## Open issues") {
		t.Fatalf("bundle issues = %+v", b.Issues)
	}
	fix := f.post(model.KindDecision, "Write saves atomically", sj.ID)
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: fix.ID, Rel: model.RelAnswers, Dst: issue.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.GetPost(f.ctx, issue.ID); got.Status != model.StatusResolved {
		t.Fatalf("issue status = %s", got.Status)
	}
	// An issue can't answer things.
	other := f.post(model.KindQuestion, "Cloud saves?", sj.ID)
	if _, err := f.s.Link(f.ctx, f.agent, LinkInput{Src: issue.ID, Rel: model.RelAnswers, Dst: other.ID}); code(err) != CodeInvalid {
		t.Fatalf("issue answering: %v", err)
	}
	// resolved can also be set directly, without a reason.
	i2 := f.post(model.KindIssue, "Typo in menu", sj.ID)
	if _, err := f.s.UpdatePost(f.ctx, f.agent, i2.ID, UpdatePostInput{Version: 1, Status: ptr(model.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	b, _ = f.s.SubjectContext(f.ctx, sj.ID, 10, false)
	if len(b.Issues) != 0 {
		t.Fatalf("resolved issues should leave the bundle: %+v", b.Issues)
	}
}

func TestExternalKindIsUserOnly(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Payments")
	if _, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindExternal, Title: "PSD3 adopted", Subjects: []string{sj.ID}}); code(err) != CodeForbidden {
		t.Fatalf("agent creating external: %v", err)
	}
	idea := f.post(model.KindIdea, "Retry failed charges", sj.ID)
	if _, err := f.s.UpdatePost(f.ctx, f.agent, idea.ID, UpdatePostInput{Version: 1, Kind: ptr(model.KindExternal)}); code(err) != CodeForbidden {
		t.Fatalf("agent changing kind to external: %v", err)
	}
	res, err := f.s.CreatePost(f.ctx, f.user, CreatePostInput{Kind: model.KindExternal, Title: "PSD3 adopted", Subjects: []string{sj.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdatePost(f.ctx, f.agent, res.Post.ID, UpdatePostInput{Version: 1, Kind: ptr(model.KindIdea)}); code(err) != CodeForbidden {
		t.Fatalf("agent changing kind from external: %v", err)
	}
	// Other edits by agents still work, like on any post.
	if _, err := f.s.UpdatePost(f.ctx, f.agent, res.Post.ID, UpdatePostInput{Version: 1, Body: ptr("Applies from 2027")}); err != nil {
		t.Fatalf("agent editing external body: %v", err)
	}
	b, _ := f.s.SubjectContext(f.ctx, sj.ID, 10, false)
	md := b.Markdown()
	if len(b.External) != 1 || !strings.Contains(md, "## External context") || strings.Index(md, "## External context") > strings.Index(md, "## Ideas") {
		t.Fatalf("external should lead the bundle:\n%s", md)
	}
}

// TestUpgradeFromV1 builds a v1 database with data, then opens it with the current code.
func TestUpgradeFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mind.db")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	v1, _ := migrationsFS.ReadFile("migrations/001_init.sql")
	stmts := []string{string(v1), "PRAGMA user_version = 1",
		`INSERT INTO authors (id, name, color, token_hash, is_human, created_at) VALUES ('a_1', 'user', '#ffffff', 'h', 1, 1)`,
		`INSERT INTO subjects (id, name, norm, kind, created_by, created_at, activity_at) VALUES ('s_1', 'Soltgame', 'soltgame', 'project', 'a_1', 1, 1)`,
		`INSERT INTO posts (id, kind, title, body, status, author_id, created_at, updated_at, activity_at) VALUES ('p_1', 'idea', 'Procedural dungeons', 'wave function collapse', 'active', 'a_1', 1, 1, 1)`,
		`INSERT INTO posts (id, kind, title, status, author_id, created_at, updated_at, activity_at) VALUES ('p_2', 'question', 'Multiplayer?', 'answered', 'a_1', 2, 2, 2)`,
		`INSERT INTO post_subjects VALUES ('p_1', 's_1'), ('p_2', 's_1')`,
		`INSERT INTO comments (id, post_id, author_id, body, created_at) VALUES ('c_1', 'p_1', 'a_1', 'remember the seed', 1)`,
		`INSERT INTO revisions (post_id, version, kind, title, body, why, status, reason, editor_id, created_at) VALUES ('p_1', 1, 'idea', 'Procedural dungeons', '', '', 'active', '', 'a_1', 1)`,
		`INSERT INTO links (src_type, src_id, rel, dst_type, dst_id, created_by, created_at) VALUES ('post', 'p_1', 'relates_to', 'post', 'p_2', 'a_1', 1)`,
	}
	for _, q := range stmts {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q[:min(40, len(q))], err)
		}
	}
	raw.Close()

	s, err := Open(path, config.Default().Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := os.Stat(path + ".before-v2"); err != nil {
		t.Errorf("pre-migration copy missing: %v", err)
	}
	p, err := s.GetPost(ctx, "p_1")
	if err != nil || len(p.Subjects) != 1 {
		t.Fatalf("post after upgrade: %+v %v", p, err)
	}
	if cs, _ := s.Comments(ctx, "p_1", 0); len(cs) != 1 {
		t.Errorf("comments lost: %d", len(cs))
	}
	if revs, _ := s.Revisions(ctx, "p_1"); len(revs) != 1 {
		t.Errorf("revisions lost: %d", len(revs))
	}
	if links, _ := s.LinksOf(ctx, "p_1"); len(links) != 1 {
		t.Errorf("links lost: %d", len(links))
	}
	hits, err := s.Search(ctx, "wave", PostFilter{})
	if err != nil || len(hits) != 1 || hits[0].ID != "p_1" {
		t.Errorf("search index broken after rebuild: %+v %v", hits, err)
	}
	// New kinds/statuses work, and FTS triggers were recreated.
	author := model.Author{ID: "a_1", IsHuman: true}
	res, err := s.CreatePost(ctx, author, CreatePostInput{Kind: model.KindIssue, Title: "Crash on load", Subjects: []string{"s_1"}})
	if err != nil {
		t.Fatal(err)
	}
	if hits, _ := s.Search(ctx, "crash", PostFilter{}); len(hits) != 1 || hits[0].ID != res.Post.ID {
		t.Errorf("new post not indexed: %+v", hits)
	}
	if _, err := s.CreatePost(ctx, author, CreatePostInput{Kind: model.KindExternal, Title: "GDPR change", Subjects: []string{"s_1"}}); err != nil {
		t.Errorf("external kind after upgrade: %v", err)
	}
	var fk int
	s.r.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	var wfk int
	s.w.QueryRow(`PRAGMA foreign_keys`).Scan(&wfk)
	if fk != 1 || wfk != 1 {
		t.Errorf("foreign keys not re-enabled: read=%d write=%d", fk, wfk)
	}
}

// TestOrientProjectScope: one agent token used from several projects can scope orient per call,
// and the scope includes sub-subjects (Soltgame → Characters → NPCs).
func TestOrientProjectScope(t *testing.T) {
	f := newFixture(t)
	game := f.subject("Soltgame")
	chars := f.subject("Characters")
	npcs := f.subject("NPCs")
	other := f.subject("Mind")
	for _, l := range []LinkInput{{Src: chars.ID, Rel: model.RelPartOf, Dst: game.ID}, {Src: npcs.ID, Rel: model.RelPartOf, Dst: chars.ID}} {
		if _, err := f.s.Link(f.ctx, f.agent, l); err != nil {
			t.Fatal(err)
		}
	}
	deep := f.post(model.KindQuestion, "How do NPCs remember the player?", npcs.ID)
	f.post(model.KindIssue, "Port clash on restart", other.ID)

	o, err := f.s.Orient(f.ctx, f.agent, "Soltgame") // by exact name
	if err != nil {
		t.Fatal(err)
	}
	if o.Project == nil || o.Project.ID != game.ID {
		t.Fatalf("project = %+v", o.Project)
	}
	if len(o.OpenQuestions) != 1 || o.OpenQuestions[0].ID != deep.ID {
		t.Errorf("sub-subject question missing: %+v", o.OpenQuestions)
	}
	if len(o.OpenIssues) != 0 {
		t.Errorf("other project's issue leaked in: %+v", o.OpenIssues)
	}
	if len(o.ProjectParts) != 1 || o.ProjectParts[0].ID != chars.ID {
		t.Errorf("project parts = %+v", o.ProjectParts)
	}
	if md := o.Markdown(); !strings.Contains(md, "Characters") {
		t.Errorf("markdown lacks sub-subjects:\n%s", md)
	}

	o, _ = f.s.Orient(f.ctx, f.agent, other.ID) // by id
	if len(o.OpenIssues) != 1 || len(o.OpenQuestions) != 0 {
		t.Errorf("mind scope: q=%d i=%d", len(o.OpenQuestions), len(o.OpenIssues))
	}
	o, _ = f.s.Orient(f.ctx, f.agent, "") // unscoped: everything
	if len(o.OpenQuestions) != 1 || len(o.OpenIssues) != 1 {
		t.Errorf("unscoped: q=%d i=%d", len(o.OpenQuestions), len(o.OpenIssues))
	}
	if _, err := f.s.Orient(f.ctx, f.agent, "No such project"); code(err) != CodeNotFound {
		t.Errorf("unknown project: %v", err)
	}
}

// TestUserPostLimits: the user's own posts allow 500 words (1000 hard); agents keep 250/500,
// and an edit is judged by who wrote the post, not who edits it.
func TestUserPostLimits(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Soltgame")
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	mk := func(by model.Author, n int) (WriteResult, error) {
		return f.s.CreatePost(f.ctx, by, CreatePostInput{Kind: model.KindIdea, Title: "T", Body: words(n), Subjects: []string{sj.ID}})
	}
	if res, err := mk(f.user, 450); err != nil || len(res.Warnings) != 0 {
		t.Fatalf("user 450 words: %v %v", res.Warnings, err)
	}
	if res, err := mk(f.user, 700); err != nil || len(res.Warnings) != 1 {
		t.Fatalf("user 700 words should warn: %v %v", res.Warnings, err)
	}
	if _, err := mk(f.user, 1100); code(err) != CodeTooLong {
		t.Fatalf("user 1100 words: %v", err)
	}
	if res, err := mk(f.agent, 300); err != nil || len(res.Warnings) != 1 {
		t.Fatalf("agent 300 words should warn: %v %v", res.Warnings, err)
	}
	if _, err := mk(f.agent, 600); code(err) != CodeTooLong {
		t.Fatalf("agent 600 words: %v", err)
	}
	// The user editing an agent's post doesn't lift the agent limit.
	res, _ := mk(f.agent, 10)
	if _, err := f.s.UpdatePost(f.ctx, f.user, res.Post.ID, UpdatePostInput{Version: 1, Body: ptr(words(600))}); code(err) != CodeTooLong {
		t.Fatalf("user editing agent post to 600 words: %v", err)
	}
	// An agent editing the user's post keeps the user limit.
	res, _ = mk(f.user, 10)
	if _, err := f.s.UpdatePost(f.ctx, f.agent, res.Post.ID, UpdatePostInput{Version: 1, Body: ptr(words(450))}); err != nil {
		t.Fatalf("agent editing user post to 450 words: %v", err)
	}
	// Comments are unchanged for everyone.
	if soft, hard := f.s.WordLimits("comment", "", true); soft != 100 || hard != 200 {
		t.Errorf("user comment limits = %d/%d", soft, hard)
	}
	if soft, _ := f.s.WordLimits("post", model.KindSummary, true); soft != 500 {
		t.Errorf("user summary soft = %d", soft)
	}
}

func TestDecisionTrail(t *testing.T) {
	f := newFixture(t)
	project, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Workshop", Kind: model.SubjectProject})
	if err != nil {
		t.Fatal(err)
	}
	topic := f.subject("Storage")
	q := f.post("question", "Which database?", topic.ID)
	d := f.post("decision", "SQLite", topic.ID)
	r, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: "decision", Title: "Local SQLite", Why: "Works offline", Subjects: []string{topic.ID}, OriginProject: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	third := f.post("idea", "Beyond two hops", topic.ID)
	for _, link := range []LinkInput{
		{Src: d.ID, Rel: "answers", Dst: q.ID},
		{Src: r.Post.ID, Rel: "refines", Dst: d.ID},
		{Src: third.ID, Rel: "refines", Dst: r.Post.ID},
	} {
		if _, err := f.s.Link(f.ctx, f.agent, link); err != nil {
			t.Fatal(err)
		}
	}
	md, err := f.s.DecisionTrail(f.ctx, q.ID)
	if err != nil || !strings.Contains(md, d.ID+" answers → "+q.ID) || !strings.Contains(md, "Written from project: Workshop") ||
		!strings.Contains(md, "Works offline") || strings.Contains(md, third.ID) || strings.Count(md, "## SQLite (") != 1 {
		t.Fatalf("trail: %v\n%s", err, md)
	}
}

func TestOriginProject(t *testing.T) {
	f := newFixture(t)
	proj, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Soltgame", Kind: model.SubjectProject})
	if err != nil {
		t.Fatal(err)
	}
	topic := f.subject("Security")
	res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "Rotate tokens", Subjects: []string{topic.ID}, OriginProject: proj.ID})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := f.s.GetPost(f.ctx, res.Post.ID); p.OriginProject != proj.ID {
		t.Fatalf("origin = %q, want %q", p.OriginProject, proj.ID)
	}
	// A non-project or unknown origin is dropped, never refused.
	for _, bad := range []string{topic.ID, "s_missing"} {
		r, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: model.KindIdea, Title: "x " + bad, Subjects: []string{topic.ID}, OriginProject: bad})
		if err != nil || r.Post.OriginProject != "" {
			t.Fatalf("origin %q: err=%v origin=%q", bad, err, r.Post.OriginProject)
		}
	}
	cr, err := f.s.AddCommentFrom(f.ctx, f.agent, res.Post.ID, "also the user token", false, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cs, _ := f.s.Comments(f.ctx, res.Post.ID, 0); len(cs) != 1 || cs[0].ID != cr.Comment.ID || cs[0].OriginProject != proj.ID {
		t.Fatalf("comment origin not stored: %+v", cs)
	}
	// Merging the project moves the origin to the target.
	target, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: "Solt", Kind: model.SubjectProject, DistinctFrom: []string{proj.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.MergeSubjects(f.ctx, f.user, proj.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.s.GetPost(f.ctx, res.Post.ID); p.OriginProject != target.ID {
		t.Fatalf("after merge origin = %q, want %q", p.OriginProject, target.ID)
	}
	if md, _ := f.s.PostContext(f.ctx, res.Post.ID); !strings.Contains(md, "Written from project: Solt") {
		t.Fatalf("post context lacks origin:\n%s", md)
	}
}

func TestProjectRulesMergeAndDelete(t *testing.T) {
	f := newFixture(t)
	mk := func(name string, distinct ...string) model.Subject {
		sj, err := f.s.CreateSubject(f.ctx, f.agent, CreateSubjectInput{Name: name, Kind: model.SubjectProject, DistinctFrom: distinct})
		if err != nil {
			t.Fatal(err)
		}
		return sj
	}
	a, b := mk("Soltgame"), mk("Rustapp")
	for i := 0; i < MaxRules+2; i++ { // no cap on project rules
		if _, err := f.s.CreateRule(f.ctx, f.user, RuleInput{Body: fmt.Sprintf("rule %d", i), Project: a.ID}); err != nil {
			t.Fatalf("project rule %d: %v", i, err)
		}
	}
	if _, err := f.s.CreateRule(f.ctx, f.user, RuleInput{Body: "Docker only", Project: a.ID, Section: model.RuleSectionSetup}); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.s.ListRules(f.ctx, ""); len(g) != 0 {
		t.Fatalf("global rules = %d, want 0", len(g))
	}
	if _, err := f.s.MergeSubjects(f.ctx, f.user, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if rs, _ := f.s.ListRules(f.ctx, b.ID); len(rs) != MaxRules+3 {
		t.Fatalf("after merge the target has %d rules, want %d", len(rs), MaxRules+3)
	}
	if err := f.s.DeleteSubject(f.ctx, f.user, b.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := f.s.AllRules(f.ctx); len(all) != 0 {
		t.Fatalf("deleting the project left %d rules", len(all))
	}
}
