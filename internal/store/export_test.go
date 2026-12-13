package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExportFiles: attachments are copied into the export and their references rewritten so
// Obsidian shows them; a missing file becomes a 404 note.
func TestExportFiles(t *testing.T) {
	f := newFixture(t)
	sj := f.subject("Bugs")
	filesDir := t.TempDir()
	shot := strings.Repeat("a1", 32) + ".png"
	clip := strings.Repeat("b2", 32) + ".webm"
	gone := strings.Repeat("c3", 32) + ".png"
	os.WriteFile(filepath.Join(filesDir, shot), []byte("png bytes"), 0o600)
	os.WriteFile(filepath.Join(filesDir, clip), []byte("webm bytes"), 0o600)
	res, err := f.s.CreatePost(f.ctx, f.agent, CreatePostInput{Kind: "issue", Title: "Crash", Subjects: []string{sj.ID},
		Body: "See ![shot](/api/files/" + shot + ") and ![old](/api/files/" + gone + ")"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddComment(f.ctx, f.agent, res.Post.ID, "Video ![clip](/api/files/"+clip+")", false); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if _, err := f.s.Export(f.ctx, out, filesDir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{shot, clip} {
		if b, err := os.ReadFile(filepath.Join(out, "files", n)); err != nil || len(b) == 0 {
			t.Errorf("%s not copied: %v", n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "files", gone)); !os.IsNotExist(err) {
		t.Error("missing file shouldn't appear in the export")
	}
	b, err := os.ReadFile(filepath.Join(out, "posts", fileName("Crash", res.Post.ID)))
	if err != nil {
		t.Fatal(err)
	}
	md := string(b)
	for _, want := range []string{"![shot](../files/" + shot + ")", "![clip](../files/" + clip + ")", "*(404 File Not Found: " + gone + ")*"} {
		if !strings.Contains(md, want) {
			t.Errorf("export lacks %q:\n%s", want, md)
		}
	}
}
