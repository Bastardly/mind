# 02 · Noise control

Goal: agents write the important things and nothing else. There's no approval inbox: agents never wait on the user.

| Feature | Behaviour | Status |
|---------|-----------|--------|
| Strict post kinds | Only idea / decision / conclusion / question / issue / summary / external. Everything else goes in a comment. `external` (outside facts that frame a subject: a law change, a third-party API change) is user-only: agents can't create it or change a post's kind to or from it (403). | ✅ |
| Word limits | comment 100/200, post 250/500, summary 400/800 (soft/hard); posts the user writes themselves 500/1000 (the author decides, not the editor; exposed to the UI via `/api/me`). Over soft: warning. Over hard: 422. `why` not counted. Set in `mind.toml`. | ✅ |
| Subject duplicate guard | `match_subjects` always returns the top candidates with scores. Create returns 409 on a strong match unless `distinct_from: [ids]` lists them; such subjects are flagged. | ✅ |
| Post similarity | Never blocks. Create returns `similar: [...]` so the agent can comment or link instead. | ✅ |
| Checkpoint rule | Agent guide: write on a user idea, a decision or conclusion, an open question, a problem not fixed now (issue), or the end of a session (summary). Otherwise comment. | ✅ |
| Ranked context | external context → decisions → open contradictions → open issues → conclusions → open questions → ideas → summaries, plus the latest 3 comments for each post. Archived and superseded posts left out. | ✅ |
| Activity view | Plain list of what was written recently, in the UI (replaces an inbox). | ✅ |

Sections are capped independently after status filtering, ordered by activity then ID descending. Section totals distinguish truncation from posts hidden by status. Normal context shows current focus and shared pins first; pinned posts do not consume regular slots. Catch-up and cross-project filters use normal activity ranking without promotion. A review date flags a focus for discussion, not automatic expiration.

## Subject matching examples (test cases)
| Input | Existing | Expected |
|-------|----------|----------|
| `cats` | Cat | exact (plural) → 409 |
| `feline` | Cat (alias *feline*) | exact (alias) → 409 |
| `Garfield the cat` | Cat | listed as candidate, **not** blocking |
| `Charcter generation` | Character generation | strong (typo) → 409 |
