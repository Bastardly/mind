package files_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mind/internal/config"
	"mind/internal/files"
	"mind/internal/model"
	"mind/internal/store"
)

func pngOf(t *testing.T, c uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{c, c, c, 255})
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func TestPrune(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mind.db"), config.Default().Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fs, err := files.New(filepath.Join(dir, "files"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	user, _, _ := st.CreateAuthor(ctx, "user", "#ffffff", true, "")
	sj, _ := st.CreateSubject(ctx, user, store.CreateSubjectInput{Name: "Bugs"})
	save := func(b []byte, alt string) files.Info {
		t.Helper()
		info, err := fs.Save(bytes.NewReader(b), alt)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	post := func(kind, body string) model.Post {
		t.Helper()
		r, err := st.CreatePost(ctx, user, store.CreatePostInput{Kind: kind, Title: kind + " " + body[:8], Body: body, Subjects: []string{sj.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return r.Post
	}
	a, b, c, d, e := save(pngOf(t, 1), "a"), save(pngOf(t, 2), "b"), save(pngOf(t, 3), "c"), save(pngOf(t, 4), "d"), save(pngOf(t, 5), "e")
	clip, err := os.ReadFile("../api/testdata/clip.webm")
	if err != nil {
		t.Fatal(err)
	}
	v := save(clip, "video")
	var sheet bytes.Buffer
	jpeg.Encode(&sheet, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	if err := fs.SaveFrames(v.Name, &sheet); err != nil {
		t.Fatal(err)
	}

	live := post(model.KindIdea, "Live idea "+a.Markdown)
	st.AddComment(ctx, user, live.ID, "Same shot as the bug: "+d.Markdown, false)
	issue := post(model.KindIssue, "Crash "+b.Markdown+" "+d.Markdown+" "+v.Markdown)
	gone := post(model.KindIdea, "Deleted "+c.Markdown)
	resolved := "resolved"
	if _, err := st.UpdatePost(ctx, user, issue.ID, store.UpdatePostInput{Version: issue.Version, Status: &resolved}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePost(ctx, user, gone.ID); err != nil {
		t.Fatal(err)
	}
	grace := 7 * 24 * time.Hour

	// Today everything is young, and the issue closed just now: nothing goes.
	res, err := files.PruneAt(ctx, st, fs, time.Now(), grace, false)
	if err != nil || len(res.Removed) != 0 || res.Kept != 6 {
		t.Fatalf("young files pruned: %+v %v", res, err)
	}

	// Ten days on: files only the closed issue, the deleted post or nothing refer to go, and the
	// video takes its frames sheet with it. d stays: a live post's journal still uses it.
	later := time.Now().Add(10 * 24 * time.Hour)
	want := []string{b.Name, c.Name, e.Name, v.Name, v.Hash + ".frames.jpg"}
	slices.Sort(want)
	dry, err := files.PruneAt(ctx, st, fs, later, grace, true)
	slices.Sort(dry.Removed)
	if err != nil || !slices.Equal(dry.Removed, want) || dry.Kept != 2 {
		t.Fatalf("dry run: %+v %v, want %v", dry, err, want)
	}
	if _, err := fs.Stat(b.Name, ""); err != nil {
		t.Fatal("dry run removed a file")
	}

	// Pasting e again (same bytes) makes it new, so it survives until its post is saved.
	old := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(filepath.Join(dir, "files", e.Name), old, old)
	save(pngOf(t, 5), "e again")
	res, err = files.PruneAt(ctx, st, fs, time.Now().Add(time.Hour), grace, false)
	if err != nil || slices.Contains(res.Removed, e.Name) {
		t.Fatalf("re-uploaded file pruned: %+v %v", res, err)
	}

	res, err = files.PruneAt(ctx, st, fs, later, grace, false)
	slices.Sort(res.Removed)
	if err != nil || !slices.Equal(res.Removed, want) {
		t.Fatalf("prune: %+v %v", res, err)
	}
	for _, n := range []string{a.Name, d.Name} {
		if _, err := fs.Stat(n, ""); err != nil {
			t.Errorf("%s should be kept: %v", n, err)
		}
	}
	for _, n := range want {
		if _, err := os.Stat(filepath.Join(dir, "files", n)); !os.IsNotExist(err) {
			t.Errorf("%s should be gone", n)
		}
	}
}
