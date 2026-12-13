// Package files stores attachments (images and webm videos) for posts and journal entries.
//
// Files live on disk, outside the database and its backups, named by the sha256 of their bytes:
// <hash>.<ext>. A post or comment refers to one with markdown: ![name](/api/files/<hash>.<ext>).
// A video can have a sidecar <hash>.frames.jpg: a contact sheet of frames the UI makes on upload,
// so agents (who can't watch video) can still see what it shows.
package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"mind/internal/store"
)

// URLPrefix is the path files are served under; references in markdown use it.
const URLPrefix = "/api/files/"

// Types maps the allowed content types (sniffed from the bytes, never trusted from the client)
// to the file extension they are stored under. SVG is left out on purpose: it can carry scripts.
var Types = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/gif":  "gif",
	"image/webp": "webp",
	"video/webm": "webm",
}

var mimeOf = func() map[string]string {
	m := map[string]string{}
	for k, v := range Types {
		m[v] = k
	}
	return m
}()

var (
	fileRE   = regexp.MustCompile(`^([0-9a-f]{64})\.(png|jpg|gif|webp|webm)$`)
	framesRE = regexp.MustCompile(`^([0-9a-f]{64})\.frames\.jpg$`)
	// refRE finds references in markdown or journal text. The hash alone is enough to find the file.
	refRE  = regexp.MustCompile(`(?:!\[([^\]\n]*)\]\()?` + regexp.QuoteMeta(URLPrefix) + `([0-9a-f]{64}\.(?:png|jpg|gif|webp|webm))`)
	hashRE = regexp.MustCompile(`[0-9a-f]{64}`)
)

// NotFound is the message for a file that isn't on disk (deleted, or a restored backup without it).
const NotFound = "404 File Not Found"

// Info describes a stored file.
type Info struct {
	Name     string `json:"name"` // <hash>.<ext>
	Hash     string `json:"hash"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	URL      string `json:"url"`
	Markdown string `json:"markdown"` // paste this into a post body or comment
	Frames   string `json:"frames,omitempty"`
}

func (i Info) IsVideo() bool { return strings.HasPrefix(i.MIME, "video/") }

// Store is the files directory.
type Store struct {
	dir string
	max int64
}

// New opens (creating if needed) the files directory. maxBytes caps one upload.
func New(dir string, maxBytes int64) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("files dir: %w", err)
	}
	return &Store{dir: dir, max: maxBytes}, nil
}

func (s *Store) MaxBytes() int64 { return s.max }

// Save stores the bytes read from r and returns their info. alt is the display name used in the
// returned markdown. The same bytes saved twice are stored once.
func (s *Store) Save(r io.Reader, alt string) (Info, error) {
	tmp, err := os.CreateTemp(s.dir, ".upload-*")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, s.max+1))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return Info{}, s.tooBig()
		}
		return Info{}, err
	}
	if n > s.max {
		return Info{}, s.tooBig()
	}
	if n == 0 {
		return Info{}, &store.Error{Code: store.CodeInvalid, Message: "empty file"}
	}
	head := make([]byte, 512)
	m, _ := tmp.ReadAt(head, 0)
	mime := http.DetectContentType(head[:m])
	ext, ok := Types[mime]
	if !ok {
		return Info{}, &store.Error{Code: store.CodeInvalid, Message: fmt.Sprintf("unsupported file type %s; allowed: png, jpg, gif, webp, webm", mime)}
	}
	if err := tmp.Close(); err != nil {
		return Info{}, err
	}
	name := hex.EncodeToString(h.Sum(nil)) + "." + ext
	dst := filepath.Join(s.dir, name)
	if _, err := os.Stat(dst); err != nil {
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return Info{}, err
		}
	} else {
		// Already stored: mark it as new again, so a prune doesn't remove it before the post
		// it's being pasted into is saved.
		now := time.Now()
		os.Chtimes(dst, now, now)
	}
	return s.Stat(name, alt)
}

func (s *Store) tooBig() error {
	return &store.Error{Code: store.CodeTooLong, Message: fmt.Sprintf("file is larger than the %d MB limit (files.max_mb in mind.toml)", s.max>>20)}
}

// Resolve turns what an agent or URL gives us (a hash, <hash>.<ext>, or a URL/markdown containing
// one) into a stored file name. A hash with no extension is looked up on disk.
func (s *Store) Resolve(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if i := strings.LastIndex(ref, URLPrefix); i >= 0 {
		ref = ref[i+len(URLPrefix):]
	}
	ref = strings.TrimRight(ref, ")")
	if fileRE.MatchString(ref) {
		return ref, nil
	}
	if hash := hashRE.FindString(ref); hash != "" && len(ref) == 64 {
		for ext := range mimeOf {
			if _, err := os.Stat(filepath.Join(s.dir, hash+"."+ext)); err == nil {
				return hash + "." + ext, nil
			}
		}
		return "", notFound(hash)
	}
	return "", &store.Error{Code: store.CodeInvalid, Message: "not a file reference; expected <sha256>.<ext>, a bare sha256, or a " + URLPrefix + "… URL"}
}

func notFound(name string) error {
	return &store.Error{Code: store.CodeNotFound, Message: NotFound + ": " + name}
}

// Stat returns the info of a stored file, or a not_found error.
func (s *Store) Stat(name, alt string) (Info, error) {
	m := fileRE.FindStringSubmatch(name)
	if m == nil {
		return Info{}, notFound(name)
	}
	fi, err := os.Stat(filepath.Join(s.dir, name))
	if err != nil {
		return Info{}, notFound(name)
	}
	if alt = cleanAlt(alt); alt == "" {
		alt = name[:12]
	}
	info := Info{Name: name, Hash: m[1], MIME: mimeOf[m[2]], Size: fi.Size(), URL: URLPrefix + name, Markdown: fmt.Sprintf("![%s](%s%s)", alt, URLPrefix, name)}
	if info.IsVideo() {
		if _, err := os.Stat(filepath.Join(s.dir, m[1]+".frames.jpg")); err == nil {
			info.Frames = URLPrefix + m[1] + ".frames.jpg"
		}
	}
	return info, nil
}

// cleanAlt keeps a display name safe inside ![…]: no brackets or newlines, not too long.
func cleanAlt(alt string) string {
	alt = strings.Map(func(r rune) rune {
		switch r {
		case '[', ']', '(', ')', '\n', '\r', '\t':
			return ' '
		}
		return r
	}, alt)
	alt = strings.Join(strings.Fields(alt), " ")
	if r := []rune(alt); len(r) > 60 {
		alt = string(r[:60])
	}
	return alt
}

// Open opens a stored file or a video's frames sheet for serving.
func (s *Store) Open(name string) (*os.File, string, time.Time, error) {
	var mime string
	if m := fileRE.FindStringSubmatch(name); m != nil {
		mime = mimeOf[m[2]]
	} else if framesRE.MatchString(name) {
		mime = "image/jpeg"
	} else {
		return nil, "", time.Time{}, notFound(name)
	}
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return nil, "", time.Time{}, notFound(name)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, "", time.Time{}, err
	}
	return f, mime, fi.ModTime(), nil
}

// SaveFrames stores the contact sheet for a stored video. It must be a JPEG. A sheet that
// already exists is kept (the video's bytes, and so its frames, never change).
func (s *Store) SaveFrames(video string, r io.Reader) error {
	info, err := s.Stat(video, "")
	if err != nil {
		return err
	}
	if !info.IsVideo() {
		return &store.Error{Code: store.CodeInvalid, Message: "frames belong to a video (.webm)"}
	}
	dst := filepath.Join(s.dir, info.Hash+".frames.jpg")
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	const maxFrames = 8 << 20
	b, err := io.ReadAll(io.LimitReader(r, maxFrames+1))
	if err != nil {
		return err
	}
	if len(b) > maxFrames {
		return &store.Error{Code: store.CodeTooLong, Message: "frames sheet is larger than 8 MB"}
	}
	if http.DetectContentType(b) != "image/jpeg" {
		return &store.Error{Code: store.CodeInvalid, Message: "frames sheet must be a JPEG"}
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// Ref is a file reference found in text.
type Ref struct {
	Alt  string
	Name string
}

// Refs returns the distinct file references in texts, in order of first appearance.
func Refs(texts ...string) []Ref {
	seen := map[string]bool{}
	var out []Ref
	for _, t := range texts {
		for _, m := range refRE.FindAllStringSubmatch(t, -1) {
			if seen[m[2]] {
				continue
			}
			seen[m[2]] = true
			out = append(out, Ref{Alt: m[1], Name: m[2]})
		}
	}
	return out
}
