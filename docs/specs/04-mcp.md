# 04 · MCP tools

When focus exists, `orient` and normal subject `get_context` label each entry by setter, user first. For open-ended planning, start with user focus, then agent focus, then issues and questions before independent recommendations. Review vague objectives read-only and report findings before suggesting a switch. Specific user requests take precedence.

When MCP `orient` resolves a project, it appends the full research guidance (`guide.Research`): run one brief `discover_related` check for a new topic, feature or issue, including a named work area without an explicit research request, and after creating an issue, question, decision or idea. For "what next?" use the current focus if set. If a follow-up adds or corrects a component, symptom or constraint not covered by the previous search, check again with the combined context before replying. Skip routine tasks, untargeted overviews and unchanged scope. Prefer a single read-only investigator, otherwise check directly. It also covers searching in general terms and where to record findings. This is client guidance: orientation itself runs no search and starts no agents.

Server instructions (`guide.Agent`) put the essentials first: session start, the checkpoint rule and the rules for subjects, similar posts, links and length. Claude Code cuts server instructions at about 4,000 characters, after the user's rules, so a test keeps the essentials within 3,500 characters. The guide only points to the research details, which orient carries in full.

`orient` includes the selected project's current focus and shared pins. Normal `get_context` shows scope pins separately and relevant focus entries. `set_focus` takes `subject` (descendant topic ID), optional `objective` and `review_on` (YYYY-MM-DD UTC) for the session project. Replaces both optional fields. Use `remove: true` to clear. Up to five topics per project. Agents can change their own entries only; pins are human-managed.

For a post, `get_context` with `trail: true` replaces the journal and attachments with a two-hop trail of answers, refinements, supersessions and contradictions. Direct links come first (30 links maximum). Posts show current status, recorded origin project when known, and excerpts of rationale and status reason.

For a project catch-up, call `get_context` with its subject `id` and `since` (`24h`, `7d`, date or RFC3339). Returns posts active since then across descendants, including closed posts separately. This shows current status, not a history of transitions. Truncated sections show displayed and total counts.

### Context budgets

For subjects and projects only, pass `{"id":"s_…","budget":"brief"}` to `get_context`. Use `brief` (1000), `standard` (4000), `deep` (12000) or a decimal string such as `"1500"` (512–100000). Omit `budget` for the original output. Orientation and individual posts are unchanged.

The returned Markdown, including its report, fits three UTF-8 bytes per estimated token. This deterministic estimate excludes transport overhead and is not a tokenizer guarantee. Leave room for the model's other inputs and reply.

Within the requested scope, try focus, shared pins, external constraints, decisions, contradictions, issues, questions, conclusions, subject details, ideas, summaries, closed posts, then recent comments on included posts. Skip entries that do not fit rather than cutting a rendered excerpt. Pins appear once. The report counts omitted entries by section, including posts beyond `per_section`; comment counts cover only the recent comments fetched for candidate posts (up to three each). Increase `budget` or `per_section` for more, or open a post by ID for its full journal.
Streamable HTTP at `/mcp`, with the same bearer token as REST. The user's global rules and then the agent guide are sent as the server instructions; a server is built per new session, so they're always current. Project rules and setup aren't in the instructions (the session's project isn't known yet); they come from `orient`.

| Tool | Purpose | Status |
|------|---------|--------|
| `orient` | Start of session: the user's rules first, then (with a project) the project's rules and setup, then projects, active subjects, open questions and issues (~300 tokens). Optional `project` (id or exact name) scopes questions/issues to that project and its sub-subjects; defaults to the agent's `--project`. Precedence: global rules > project rules and setup > the guide; project rules and setup win over repo docs | ✅ |
| `search` | Full-text search with filters | ✅ |
| `discover_related` | Read-only cross-project research by `q`, seed post `id`, or both. Returns 3 leads at `brief`, 10 at `standard`, 25 at `deep`, each with its matched terms; no implicit context injection or links. | ✅ |
| Recording research | The primary agent writes one comment with useful findings on the post they help: the seed, the post being worked on, or the one just created. If none fits, it reports to the user instead of guessing. It names each source project and its full plain-text post ID for automatic linking. `discover_related` ends with where to record: the seed `id`, or with only `q`, the post being worked on. This does not create graph relationships. | ✅ |
| `match_subjects` | Subject candidates before creating one | ✅ |
| `get_context` | Subject bundle, or a post with its journal. For a post, the files referenced in its body, `why` and journal follow as an "Attachments" section: a caption per file, then the image (up to 6; the rest are listed for `get_file`). Images over 1568 px or 1 MB are scaled to fit 1568 px (PNG kept if ≤1 MB, else JPEG). A video shows its frames sheet, or a note if it has none. A missing file says "404 File Not Found" | ✅ |
| `get_file` | One file, given as its URL, `<sha256>.<ext>`, the bare hash, or the markdown reference. Same rendering as above; a missing file is an error | ✅ |
| `create_subject` | With `distinct_from` override | ✅ |
| `update_subject` | Description, aliases, parents, merge | ✅ |
| `create_post` | With `subjects[]`. Agents always write as themselves: no `posted_as_user`/`verbatim` (store rejects them for non-human authors, on posts, edits and comments). When the session has a project and the kind is issue, question, decision or idea, the response ends with a reminder to run `discover_related` with the new post's id and record useful findings as a comment on it, unless the work is routine. No search runs automatically. | ✅ |
| `update_post` | Content, status + reason, subjects (version required) | ✅ |
| `add_comment` | Journal entry (promoting a comment is UI/REST only) | ✅ |
| `link` | Link subjects or posts, incl. `answers` and `supersedes` | ✅ |

Uploading through MCP is left out on purpose (base64 through the model costs tokens); agents POST bytes to `/api/files`, as the guide says.

Session project: each MCP session remembers the project `orient` resolved (falling back to the agent's `--project`). `create_post` and `add_comment` stamp it as `origin_project`, so a post shows which workspace wrote it even when one agent token serves many repos. `get_context` on a post prints "Written from project: …"; journal entries from another project say "from …". Revisions don't record it.

Use `get_context` on a project with `from_other: true` to find posts filed there or under descendants but written from another project. Optional `since` filters by activity. Unknown origins and posts with only foreign comments don't qualify.

`discover_related` requires the session project or agent default. It searches active, resolved and answered posts and journal entries filed under other projects (including descendants), excluding posts also filed under the current project. Filing, not recorded origin, determines membership. A seed excludes itself and explicitly linked posts. The first 24 distinct searchable words from `q` then seed title, body and rationale are ORed in FTS. English function words and number words are skipped, and singular/plural forms count as one term. The best matching snippet per post is kept, and the top 60 by BM25 are re-ranked by one blended score: BM25 relative to the best candidate × the share of query terms the post or its journal matches (relative to the best candidate) × recency (180-day half-life on `activity_at`, floor 50%) × 1.25 for resolved/answered. Results identify one source project, post ID, status, the matched terms (`Matched n/total: …`, up to six listed), excerpt and a current recorded answer when available.

For ID-only discovery, reserve up to four of the 24 terms per selected seed journal entry. Take the newest entry with at least two distinct significant words, then up to two older entries with positive word overlap with the post, highest overlap first, newest first on ties. Status transitions contribute only their reason. Unused slots revert to the post. A nonblank `q` disables seed journal expansion.

`budget` uses the context presets or decimal strings, default `brief` for this tool only. It also sets the number of leads: budget/400, at least 3 and at most 25 (brief 3, standard 10, deep 25). The three-bytes-per-token estimate covers the response including omission notices, not follow-up calls. The client handles semantic assessment, optionally via a read-only researcher. Delegation is guidance, not a new permission level. A result is neither an instruction nor proof that a solution worked.

Verified with the Go MCP client over real HTTP (automated test): ✅  
Verified inside Claude Code (`claude mcp add`) from another project: ✅ (confirmed by the user 2026-11-28)
