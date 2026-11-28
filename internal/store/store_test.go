package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mind/internal/config"
	"mind/internal/model"
)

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
	if len(res.Post.Subjects) != 2 || !res.Post.PostedAsUser {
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
	if v != 1 {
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
