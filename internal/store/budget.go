package store

import (
	"fmt"
	"strconv"
	"strings"

	"mind/internal/guide"
	"mind/internal/model"
)

// ContextBudget estimates one token per three UTF-8 bytes, not a model-specific count.
type ContextBudget int

func ParseContextBudget(value string) (ContextBudget, error) {
	switch value {
	case "brief":
		return 1000, nil
	case "standard":
		return 4000, nil
	case "deep":
		return 12000, nil
	}
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil || n < 512 || n > 100000 {
		return 0, errf(CodeInvalid, "budget must be brief, standard, deep or 512-100000 estimated tokens")
	}
	return ContextBudget(n), nil
}

type budgetSection struct {
	title   string
	total   int
	lines   []string
	postIDs []string
	shown   int
}

func (b Bundle) budgetSections() []budgetSection {
	var sections []budgetSection
	add := func(title string, total int, lines []string) {
		if total > 0 {
			sections = append(sections, budgetSection{title: title, total: total, lines: lines})
		}
	}
	var focus, conflicts, refs []string
	commentCount := 0
	for _, f := range b.Focus {
		var w strings.Builder
		writeFocusEntries(&w, []Focus{f})
		focus = append(focus, w.String())
	}
	add("Current focus", len(focus), focus)

	// A pin can also be among the ranked posts. Represent it only once.
	pinned := make(map[string]bool)
	posts := func(title, key string, list []model.Post) {
		total := max(len(list), b.Totals[key])
		var lines []string
		var ids []string
		for _, p := range list {
			if pinned[p.ID] {
				total--
				continue
			}
			if key == "" {
				pinned[p.ID] = true
			}
			var w strings.Builder
			b.writePost(&w, p)
			lines = append(lines, w.String())
			ids = append(ids, p.ID)
			commentCount += len(b.Comments[p.ID])
		}
		if total > 0 {
			sections = append(sections, budgetSection{title: title, total: total, lines: lines, postIDs: ids})
		}
	}
	posts("Shared pins", "", b.Pins)
	posts("External context", model.KindExternal, b.External)
	posts("Decisions", model.KindDecision, b.Decisions)
	for _, c := range b.Contradictions {
		conflicts = append(conflicts, fmt.Sprintf("- %s \"%s\" ⟷ %s \"%s\"\n", c.A.ID, c.A.Title, c.B.ID, c.B.Title))
	}
	add("Open contradictions", len(conflicts), conflicts)
	posts("Open issues", model.KindIssue, b.Issues)
	posts("Open questions", model.KindQuestion, b.Questions)
	posts("Conclusions", model.KindConclusion, b.Conclusions)
	if b.Subject.Description != "" {
		refs = append(refs, b.Subject.Description+"\n")
	}
	if len(b.Subject.Aliases) > 0 {
		refs = append(refs, "Aliases: "+strings.Join(b.Subject.Aliases, ", ")+"\n")
	}
	links := func(label string, list []model.Ref) {
		for _, r := range list {
			refs = append(refs, fmt.Sprintf("- %s: %s (%s)\n", label, r.Title, r.ID))
		}
	}
	links("Part of", b.Subject.Parents)
	links("Sub-subject", b.Children)
	links("Related", b.Related)
	add("Subject details", len(refs), refs)
	posts("Ideas", model.KindIdea, b.Ideas)
	posts("Summaries", model.KindSummary, b.Summaries)
	posts("Closed", "closed", b.Closed)
	// Fill this last section only for posts that fit.
	add("Recent comments", commentCount, nil)
	return sections
}

// WithBudget reserves space for the omission report before admitting complete entries.
func (b Bundle) WithBudget(limit ContextBudget) (string, error) {
	if limit == 0 {
		return b.Markdown(), nil
	}
	var w strings.Builder
	b.writeHeading(&w)
	if b.Hidden > 0 {
		fmt.Fprintf(&w, "%d closed posts hidden; search by status.\n", b.Hidden)
	}
	sections := b.budgetSections()
	report := func(used ContextBudget) string {
		var omitted []string
		for _, s := range sections {
			if s.shown < s.total {
				omitted = append(omitted, fmt.Sprintf("%s %d", s.title, s.total-s.shown))
			}
		}
		line := fmt.Sprintf("\nBudget: ~%d/%d tokens (3 bytes/token).\n", used, limit)
		if len(omitted) > 0 {
			line += "Omitted: " + strings.Join(omitted, "; ") + ". Increase budget or per_section, or open a post by ID.\n"
		}
		return line
	}
	available := int(limit)*3 - len(report(limit))
	if w.Len() > available {
		return "", errf(CodeInvalid, "budget too small for subject heading and omission counts; increase budget")
	}
	for i := range sections {
		s := &sections[i]
		header := "\n## " + s.title + "\n"
		if s.title == "Current focus" {
			header += guide.FocusGuidance + "\n"
		}
		for j, line := range s.lines {
			if w.Len()+len(header)+len(line) > available {
				continue
			}
			w.WriteString(header)
			header = ""
			w.WriteString(line)
			s.shown++
			if len(s.postIDs) > 0 {
				id := s.postIDs[j]
				for _, c := range b.Comments[id] {
					journal := &sections[len(sections)-1]
					journal.lines = append(journal.lines, fmt.Sprintf("- %s · %s %s: %s\n", id, c.CreatedAt.Format("2006-01-02"), b.Authors[c.AuthorID], oneLine(c.Body, 200)))
				}
			}
		}
	}
	// Include the report itself in the estimate, even across a digit boundary.
	used := limit
	for {
		footer := report(used)
		next := ContextBudget((w.Len() + len(footer) + 2) / 3)
		if next == used {
			return w.String() + footer, nil
		}
		used = next
	}
}
