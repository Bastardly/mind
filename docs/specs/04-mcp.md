# 04 · MCP tools

Streamable HTTP at `/mcp`, with the same bearer token as REST. The user's rules and then the agent guide are sent as the server instructions; a server is built per new session, so they're always current.

| Tool | Purpose | Status |
|------|---------|--------|
| `orient` | Start of session: the user's rules first, then projects, active subjects, open questions and issues (~300 tokens). Optional `project` (id or exact name) scopes questions/issues to that project and its sub-subjects; defaults to the agent's `--project` | ✅ |
| `search` | Full-text search with filters | ✅ |
| `match_subjects` | Subject candidates before creating one | ✅ |
| `get_context` | Subject bundle, or a post with its journal | ✅ |
| `create_subject` | With `distinct_from` override | ✅ |
| `update_subject` | Description, aliases, parents, merge | ✅ |
| `create_post` | With `subjects[]`. Agents always write as themselves: no `posted_as_user`/`verbatim` (store rejects them for non-human authors, on posts, edits and comments) | ✅ |
| `update_post` | Content, status + reason, subjects (version required) | ✅ |
| `add_comment` | Journal entry (promoting a comment is UI/REST only) | ✅ |
| `link` | Link subjects or posts, incl. `answers` and `supersedes` | ✅ |

Verified with the Go MCP client over real HTTP (automated test): ✅  
Verified inside Claude Code (`claude mcp add`) from another project: ✅ (confirmed by the user 2026-11-28)
