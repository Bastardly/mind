# 05 · Config & agent handoff

| Item | Status |
|------|--------|
| `mind.toml` with commented defaults (server, backup, limits) | ✅ |
| First `mind serve` creates the human author and prints the UI token once | ✅ |
| `mind agent add <name> --color <hex> [--project s_…]` creates a token | ✅ |
| Writes `agents/<name>.toml` (permissions 0600): URLs, token, project, `claude mcp add` command, CLAUDE.md snippet, guide | ✅ |
| `mind agent list` / `mind agent revoke <name>` | ✅ |
| `data/` and `agents/` in `.gitignore` | ✅ |
