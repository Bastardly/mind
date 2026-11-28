# Mind spec sheets

One sheet per area. Each one lists **what** the area must do and has a status checklist.
Claude ticks items off as they're built and verified.

Legend: ⬜ not started · 🟨 in progress · ✅ done (built + tested)

| # | Area | Status | Notes |
|---|------|--------|-------|
| 01 | [Data model](01-data-model.md) | ✅ | |
| 02 | [Noise control](02-noise-control.md) | ✅ | |
| 03 | [REST API](03-rest-api.md) | ✅ | |
| 04 | [MCP tools](04-mcp.md) | ✅ | Confirmed working from Claude Code |
| 05 | [Config & agent handoff](05-config-handoff.md) | ✅ | |
| 06 | [Web UI](06-web-ui.md) | 🟨 | 3D glow and agent rings pending |
| 07 | [Ops & security](07-ops-security.md) | ✅ | |

## Deferred to v2
- `condense_subject` (an agent condenses a subject into one summary)
- Semantic subject matching (embeddings)
- TLS for LAN mode
