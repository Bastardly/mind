package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mind/internal/store"
)

// PruneResult lists what a prune removed (or, in a dry run, would remove).
type PruneResult struct {
	Removed []string `json:"removed"`
	Bytes   int64    `json:"bytes"`
	Kept    int      `json:"kept"`
}

// Prune deletes files nothing live refers to any more. A file is kept while a post's body, why
// or journal refers to it, unless that post is an issue that was closed (resolved, rejected,
// archived) more than grace ago. A file younger than grace is always kept, so an upload that
// isn't saved in a post yet survives. A video's frames sheet goes with its video.
func Prune(ctx context.Context, st *store.Store, fs *Store, grace time.Duration, dryRun bool) (PruneResult, error) {
	return PruneAt(ctx, st, fs, time.Now(), grace, dryRun)
}

// PruneAt is Prune as if it were now (tests move the clock forward).
func PruneAt(ctx context.Context, st *store.Store, fs *Store, now time.Time, grace time.Duration, dryRun bool) (PruneResult, error) {
	cutoff := now.Add(-grace)
	texts, err := st.FileRefTexts(ctx, cutoff)
	if err != nil {
		return PruneResult{}, err
	}
	keep := map[string]bool{}
	for _, r := range Refs(texts...) {
		keep[r.Name] = true
	}
	return fs.prune(keep, now, cutoff, dryRun)
}

func (s *Store) prune(keep map[string]bool, now, cutoff time.Time, dryRun bool) (PruneResult, error) {
	var res PruneResult
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return res, err
	}
	videos := map[string]bool{} // hashes of videos that stay
	type cand struct {
		name string
		size int64
	}
	var gone, sheets []cand
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		name := e.Name()
		switch {
		case fileRE.MatchString(name):
			if keep[name] || fi.ModTime().After(cutoff) {
				res.Kept++
				if strings.HasSuffix(name, ".webm") {
					videos[name[:64]] = true
				}
				continue
			}
			gone = append(gone, cand{name, fi.Size()})
		case framesRE.MatchString(name):
			sheets = append(sheets, cand{name, fi.Size()})
		case strings.HasPrefix(name, ".upload-") && fi.ModTime().Before(now.Add(-24*time.Hour)):
			gone = append(gone, cand{name, fi.Size()}) // left behind by an interrupted upload
		}
	}
	for _, f := range sheets {
		if !videos[f.name[:64]] {
			gone = append(gone, f)
		}
	}
	for _, f := range gone {
		if !dryRun {
			if err := os.Remove(filepath.Join(s.dir, f.name)); err != nil && !os.IsNotExist(err) {
				return res, err
			}
		}
		res.Removed = append(res.Removed, f.name)
		res.Bytes += f.size
	}
	return res, nil
}
