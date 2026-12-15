# 01 · Data model

Storage: SQLite (modernc, pure Go), WAL mode, one writer connection. IDs are prefixed ULIDs (`a_` author, `s_` subject, `p_` post, `c_` comment).

## Entities
- **Project focus**: up to five descendant topics per project, with owner, optional 200-character objective and optional UTC review day. Only `part_of` establishes membership. Agents may manage their own entries; user edits take ownership.
- **Filter presets** (009): named settings per human author, independent of knowledge, activity and agent context. References to missing subjects or focus projects are ignored on application.
- **Shared pins**: user-curated, up to five per scope. Topics accept directly attached posts; projects also accept posts under descendant topics. Active and parked posts qualify. Closing a post retires its pins. Removing the last membership path clears affected pins and focus. Personal favorites are independent.
- **Favorite**: personal human author/post pair with saved time. Removed on post deletion, independent of post status, revisions and activity.
- **Author**: name, colour, token hash, `is_human`, optional default project. The server takes the author from the token.
- **Subject**: name, `kind` = `topic | project`, description, aliases, `activity_at`, `flagged_distinct`.
- **Post**:
  - `kind` = `idea | decision | conclusion | question | issue | summary | external` (`external`: an outside fact that frames a subject; only the user writes these)
  - title, body (markdown), `why` (required for decision and conclusion)
  - `status` = `active | parked | answered | resolved | rejected | superseded | archived`. `reason` is required for rejected and superseded.
  - `posted_as_user`, `verbatim` (set only for posts the user writes with their own token; older agent posts may still carry them), `version`, `activity_at`
  - at least one subject
- **Comment** (the journal): short, added to and never edited, attached to a post. Can be promoted to a post.
- **Link** (typed):
  - post→post: `relates_to`, `refines`, `contradicts`, `supersedes`, `answers` (answer → question or issue)
  - subject→subject: `part_of` (hierarchy, multiple parents, no cycles), `relates_to`
- **Revision**: a full snapshot of the post after every write.
- **File** (attachment): not in the database. Kept in `files.dir` (default `data/files/`) as `<sha256>.<ext>` and referenced from a post body or comment as `![name](/api/files/<sha256>.<ext>)`. A webm can have a `<sha256>.frames.jpg` sheet. Files are not backed up. Cleanup (`files.Prune`, daily + on start + `mind files prune [--dry-run]`): a file is kept while the body, `why` or journal of a post refers to it, except issues that are resolved/rejected/archived and whose `activity_at` is older than `files.grace_days` (default 7). Files younger than the grace period are always kept; re-uploading the same bytes renews the file's mtime. Revisions don't keep files. A frames sheet goes with its video; `.upload-*` temp files older than a day are removed. `files.prune = false` turns it off.

## Rules
| Rule | Status |
|------|--------|
| Every post has ≥1 subject | ✅ |
| `why` required for decision/conclusion | ✅ |
| `reason` required for rejected/superseded, also written to the journal | ✅ |
| `supersedes` link sets the target to `superseded` | ✅ |
| `answers` link sets a question to `answered`, an issue to `resolved` | ✅ |
| A contradiction is *open* while both sides are active, parked, answered or resolved | ✅ |
| `part_of` cycles rejected | ✅ |
| Link rel checked against the allowed type pairs | ✅ |
| `activity_at` bumped on writes only, never on reads (also bumps the post's subjects) | ✅ |
| Updates require `version`; a stale version gives a conflict | ✅ |
| Promoting a comment creates a post with the same subjects, linked with `refines` and a back-reference | ✅ |
| Attach an existing post to more subjects (reuse across projects) | ✅ |
| Subject merge moves posts, aliases and links; the old name becomes an alias | ✅ |
| Migrations embedded and tracked with `PRAGMA user_version` | ✅ |
| Migrations write `mind.db.before-vN` first, run with foreign keys off, and check foreign keys before committing | ✅ |
| v2: kind `issue` + status `resolved` (posts table rebuilt; rowids kept for search). Tested on a copy of real data: no rows lost | ✅ |
| v3: `rules` table (the user's rules for agents: `id`, `body`, `created_by`, timestamps). Human-only writes, ≤80 words each, ≤30 rules. Tested on a copy of real data | ✅ |
| v6: project rules: `rules.subject_id` (a project; NULL = global, `ON DELETE CASCADE`, moved on subject merge) and `rules.section` (`rule` \| `setup`; setup needs a project). ≤30 global rules; no cap per project. Tested on a copy of real data (v5 → v6) | ✅ |
| v4: kind `external` (posts table rebuilt the same way as v2; rowids kept). Only the user may create it or change a post's kind to/from it. Tested on a copy of real data: no rows lost, search intact | ✅ |
| v5: `origin_project` on posts and comments: the project of the writing session (see 04). Nullable, `ON DELETE SET NULL`, set once at creation, moved on subject merge. A non-project or unknown origin is dropped, never refused. Older rows stay NULL. Tested on a copy of real data | ✅ |
