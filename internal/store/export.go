package store

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mind/internal/model"
)

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9._ -]+`)

func fileName(title, id string) string {
	t := strings.TrimSpace(unsafeName.ReplaceAllString(title, ""))
	if len(t) > 60 {
		t = t[:60]
	}
	return t + " (" + id + ").md"
}

func yamlStr(s string) string { return fmt.Sprintf("%q", s) }

// fileRefRE matches an attachment reference: ![alt](/api/files/<sha256>.<ext>) or the bare URL.
var fileRefRE = regexp.MustCompile(`(!\[[^\]\n]*\]\()?/api/files/([0-9a-f]{64}\.(?:png|jpg|gif|webp|webm))(\))?`)

// exportFiles copies attachments into dir/files as texts refer to them, and rewrites the
// references to ../files/<name> (posts live in dir/posts). A file missing from filesDir becomes
// the text "404 File Not Found".
type exportFiles struct {
	from, to string
	copied   map[string]bool
	err      error
}

func (x *exportFiles) rewrite(text string) string {
	return fileRefRE.ReplaceAllStringFunc(text, func(m string) string {
		sub := fileRefRE.FindStringSubmatch(m)
		name := sub[2]
		if !x.copied[name] {
			if err := copyFile(filepath.Join(x.from, name), filepath.Join(x.to, name)); err != nil {
				if !os.IsNotExist(err) && x.err == nil {
					x.err = err
				}
				return "*(404 File Not Found: " + name + ")*"
			}
			x.copied[name] = true
		}
		return sub[1] + "../files/" + name + sub[3]
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Export writes the mind as markdown files with front matter (subjects/ and posts/),
// using [[wikilinks]] so Obsidian can open the folder as a vault. Attachments referenced by
// posts and journals are copied from filesDir into files/ ("" skips them).
func (s *Store) Export(ctx context.Context, dir, filesDir string) (int, error) {
	fx := &exportFiles{from: filesDir, to: filepath.Join(dir, "files"), copied: map[string]bool{}}
	rw := func(t string) string {
		if filesDir == "" {
			return t
		}
		return fx.rewrite(t)
	}
	subjects, err := s.ListSubjects(ctx, SubjectFilter{})
	if err != nil {
		return 0, err
	}
	posts, err := s.ListPosts(ctx, PostFilter{Limit: 1000000})
	if err != nil {
		return 0, err
	}
	authors, err := s.ListAuthors(ctx)
	if err != nil {
		return 0, err
	}
	names := map[string]string{}
	for _, a := range authors {
		names[a.ID] = a.Name
	}
	link := map[string]string{} // id → wikilink target (file name without .md)
	for _, sj := range subjects {
		link[sj.ID] = strings.TrimSuffix(fileName(sj.Name, sj.ID), ".md")
	}
	for _, p := range posts {
		link[p.ID] = strings.TrimSuffix(fileName(p.Title, p.ID), ".md")
	}
	wl := func(id string) string { return "[[" + link[id] + "]]" }
	for _, d := range []string{"subjects", "posts"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return 0, err
		}
	}
	n := 0
	for _, sj := range subjects {
		var w strings.Builder
		fmt.Fprintf(&w, "---\nid: %s\ntype: subject\nkind: %s\nname: %s\naliases: [%s]\ncreated: %s\n---\n\n# %s\n\n%s\n",
			sj.ID, sj.Kind, yamlStr(sj.Name), quoteAll(sj.Aliases), sj.CreatedAt.Format("2006-01-02T15:04:05Z"), sj.Name, sj.Description)
		if len(sj.Parents) > 0 {
			w.WriteString("\nPart of: ")
			for i, p := range sj.Parents {
				if i > 0 {
					w.WriteString(", ")
				}
				w.WriteString(wl(p.ID))
			}
			w.WriteString("\n")
		}
		if err := os.WriteFile(filepath.Join(dir, "subjects", fileName(sj.Name, sj.ID)), []byte(w.String()), 0o644); err != nil {
			return n, err
		}
		n++
	}
	for _, p := range posts {
		var w strings.Builder
		subs := make([]string, len(p.Subjects))
		for i, r := range p.Subjects {
			subs[i] = yamlStr(wl(r.ID))
		}
		fmt.Fprintf(&w, "---\nid: %s\ntype: post\nkind: %s\nstatus: %s\nauthor: %s\nposted_as_user: %t\nverbatim: %t\nversion: %d\ncreated: %s\nupdated: %s\nsubjects: [%s]\n---\n\n# %s\n\n%s\n",
			p.ID, p.Kind, p.Status, yamlStr(names[p.AuthorID]), p.PostedAsUser, p.Verbatim, p.Version,
			p.CreatedAt.Format("2006-01-02T15:04:05Z"), p.UpdatedAt.Format("2006-01-02T15:04:05Z"), strings.Join(subs, ", "), p.Title, rw(p.Body))
		if p.Why != "" {
			fmt.Fprintf(&w, "\n**Why:** %s\n", rw(p.Why))
		}
		if p.Reason != "" {
			fmt.Fprintf(&w, "\n**Reason (%s):** %s\n", p.Status, p.Reason)
		}
		links, err := s.LinksOf(ctx, p.ID)
		if err != nil {
			return n, err
		}
		if len(links) > 0 {
			w.WriteString("\n## Links\n")
			for _, l := range links {
				if l.SrcID == p.ID {
					fmt.Fprintf(&w, "- %s %s\n", l.Rel, wl(l.DstID))
				} else {
					fmt.Fprintf(&w, "- %s by %s\n", l.Rel, wl(l.SrcID))
				}
			}
		}
		cs, err := s.Comments(ctx, p.ID, 0)
		if err != nil {
			return n, err
		}
		if len(cs) > 0 {
			w.WriteString("\n## Journal\n")
			for _, c := range cs {
				fmt.Fprintf(&w, "- %s **%s**: %s\n", c.CreatedAt.Format("2006-01-02 15:04"), names[c.AuthorID], rw(c.Body))
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "posts", fileName(p.Title, p.ID)), []byte(w.String()), 0o644); err != nil {
			return n, err
		}
		n++
	}
	if fx.err != nil {
		return n, fmt.Errorf("copy attachments: %w", fx.err)
	}
	rules, err := s.AllRules(ctx)
	if err != nil {
		return n, err
	}
	if len(rules) > 0 {
		var md strings.Builder
		md.WriteString("# Rules for agents\n")
		head := ""
		for _, r := range rules {
			h := "Global"
			if r.Project != "" {
				h = s.subjectName(ctx, r.Project) + " · " + map[string]string{model.RuleSectionRule: "rules", model.RuleSectionSetup: "setup"}[r.Section]
			}
			if h != head {
				head = h
				md.WriteString("\n## " + h + "\n")
			}
			md.WriteString("- " + strings.ReplaceAll(strings.TrimSpace(r.Body), "\n", "\n  ") + "\n")
		}
		if err := os.WriteFile(filepath.Join(dir, "rules.md"), []byte(md.String()), 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func quoteAll(ss []string) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = yamlStr(s)
	}
	return strings.Join(out, ", ")
}
