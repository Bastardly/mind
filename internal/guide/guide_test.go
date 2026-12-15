package guide

import (
	"strings"
	"testing"
)

// Claude Code cuts MCP server instructions at about 4,000 characters, and the
// user's rules come first. Keep everything an agent must not miss well inside.
func TestEssentialsFit(t *testing.T) {
	end := strings.Index(Agent, "## Priorities")
	if end < 0 {
		t.Fatal(`guide lost its "## Priorities" section, which marks the end of the essentials`)
	}
	if end > 3500 {
		t.Fatalf("essentials are %d characters; keep them within 3500 so they survive instruction truncation", end)
	}
	for _, must := range []string{"orient", "get_context", "checkpoint rule", "add_comment", "match_subjects", "Similar posts", "answers"} {
		if !strings.Contains(Agent[:end], must) {
			t.Errorf("essentials miss %q", must)
		}
	}
	t.Logf("essentials %d of %d characters", end, len(Agent))
}
