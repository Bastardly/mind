# 06 · Web UI

Built into the binary and served at `/`. Login is a token prompt.

| Feature | Status |
|---------|--------|
| 3D galaxy: subjects = small stars, projects biggest, posts orbit their subjects | ✅ |
| 2D toggle (same data) | ✅ |
| Colour = author; the user's posts are white. (Older agent posts marked `posted_as_user` keep a ring in the agent's colour.) | ✅ (2D and 3D) |
| Brightness fades with `activity_at`; rejected/archived dimmed | ✅ Active posts and projects glow; recent stars pulse. Personal favorites stay yellow with a double glow in 2D and 3D regardless of age or status. Filters still dim them. |
| Subjects (not projects) take less focus: half the radius and no glow in 2D and 3D, half-size labels in 3D. Posts are drawn as five-pointed stars (2D canvas path, 3D camera-facing sprite) so they don't read as subjects (circles/spheres). Subject-to-subject/project (`part_of`) lines are drawn at 50% opacity. Post-to-subject (`about`) lines are stronger in 2D (40% opacity, 0.4 wide) than in 3D (16%), because 2D canvas lines are hairlines | ✅ |
| 3D extras: distant starfield backdrop; subject labels at a constant readable size | ✅ |
| The Center: a fixed, softly pulsing core at the origin that only projects link to (gold threads with drifting particles). UI-only, not stored. Clicking it frames the whole galaxy | ✅ (2D and 3D) |
| Clicking the Center opens "How agents use the mind": the user's rules (add / edit / remove, numbered, markdown) and the built-in guide (read-only, collapsible). Agents see it read-only | ✅ |
| A project's panel has "For agents in this project": its Rules and Setup, each with add / edit / remove (user only). Collapsed when empty | ✅ |
| Link colour by type; `contradicts` red; labels on hover | ✅ |
| Left-drag empty space to pan and scroll to zoom in both views. Right-drag to rotate in 3D. Dragging a star still moves it. | ✅ |
| Hover a star for 200 ms to thicken its visible direct links and add a soft glow in each relationship's colour in 2D and 3D. Unrelated lines fade over 250 ms and lose moving particles. Leaving fades back over 250 ms to the selection or filtered overview. Brief passes don't change the lines. | ✅ |
| Search + filters (author, kind, status, subject, date); non-matches fade; "fly to" | ✅ |
| Selecting a search result by click or Enter clears the query, results and search highlighting without resetting filters. Back restores the search. | ✅ |
| Filters persist across reloads (`mind.filters`). The browser remembers the selected preset per account and restores it after graph and preset loading. Manual changes clear the selection. Missing presets fall back to local filters. Search text and open panels are not saved. A missing subject is dropped. | ✅ |
| "Show posts as a list" in the filter panel: a second column lists matching posts grouped project → subject → post (newest first), with kind, status, author and created-date tags. A post shows under each of its subjects; subjects under no project go under "Other subjects". Clicking a title opens the post like clicking its star. The on/off setting persists (localStorage `mind.postList`) | ✅ |
| The graph is sized to the window on every resize and on each 2D/3D switch | ✅ |
| Detail panel: markdown, journal timeline + add comment + promote, links, subjects, revisions | ✅ |
| Bare URLs and post/subject ids (`p_…`, `s_…`) in markdown and journal comments become links. Ids open the item in the app (title on hover), and URLs open in a new tab. `c_…` ids are not linked | ✅ |
| Post and subject panels show the item's id as a tag; clicking it copies the id (falls back to `execCommand('copy')` outside a secure context) | ✅ |
| Post panel shows "from <project>" when the post was written from a project it isn't attached to (`origin_project`) | ✅ |
| Links are edited in the create/edit post dialog: pick a relation, then search **posts you wrote yourself** (agent posts are left out to keep the list short). Link-only edits add no revision | ✅ |
| Related post from a post: "New post that [relation] this post" row on the post panel. Opens the new-post dialog with the link (new → this post), the post's subjects and a suggested kind (answers → decision; refines/supersedes → same kind; else idea) prefilled. `answers` is offered only on questions and issues | ✅ |
| The Favorite badge in post metadata toggles a personal bookmark. Favorites in the toolbar loads saved posts across projects and browsers for the same human account. | ✅ |
| Click outside History or Decision trail to close it without scrolling. Forms ignore backdrop clicks. | ✅ |
| Set current focus on a project or topic. User-set entries appear first; each entry identifies who set it. Focused topics pulse teal in both views; Filters → Focus mode selects a project's focused topics, direct posts and immediate neighbors. Reset restores the full galaxy. | ✅ |
| Post → Pin… selects a topic or project. Shared pins appear above regular direct posts. Only the human can manage them. | ✅ |
| Project → From other projects lists posts filed in this project tree with a different recorded origin. The origin tag opens the source project. | ✅ |
| Project → Connections groups shared subjects, shared posts and explicit links by other project. Membership follows filing and `part_of`, not origin. Links retain direction. Unrelated stars dim in both views until leaving; Back restores the view. | ✅ |
| Subject panel lists External context first (kind `external`, amber tag) | ✅ |
| Post → Decision trail groups direct links and posts two links away. Click a title to open the post. Shows status, recorded origin, rationale and direction for answers, refinements, supersessions and contradictions. | ✅ |
| Direct posts separate closed history. Catch up (24h/7d/30d) includes descendants, grouped by current status and kind. Truncated sections show displayed vs total counts. | ✅ |
| Create / edit posts; status change (reason required for reject/supersede); attach to another subject | ✅ |
| Named filters (human only): Save as, confirm replacement, select or delete. Delete current filter is visibly disabled unless a saved preset is selected. Synced across browsers, including focus mode, list and line visibility but not search. Applying a preset is local. | ✅ |
| One toolbar selector beside Search (funnel and magnifying glass icons) controls the galaxy and Activity. `--Show all--` clears filters without clearing search. Unsaved restrictions show Custom filters. Only Filters manages presets. | ✅ |
| Activity follows Who (actor), current post kind/status, subject and focus before limiting. Active within overrides Today/Week/Month until cleared. Flagged subjects remain a separate scope-aware reminder. | ✅ |
| Subjects of kind `topic` are labelled "subject" in the UI (only projects get their own label); the stored kind stays `topic` | ✅ |
| Strict CSP + DOMPurify | ✅ |
| Attachments: paste, drop, or "Add files" under the post body (new/edit dialog) and the journal box. Only png, jpg, gif, webp, webm; others get a toast. Pasted `image.png` is named "screenshot". A marker shows while uploading, then the returned markdown is inserted at the cursor, with thumbnails under the box | ✅ |
| File references render in post bodies (markdown) and journal entries (plain text): images (click for a full-size view on top of everything, Esc closes) and `<video controls>`. A DOMPurify hook strips the `src` of `/api/files/` images so nothing loads without the token. They are fetched with it and shown from `blob:` URLs, cached per hash. Missing files show a dashed "404 File Not Found" box. CSP adds `media-src 'self' blob:` | ✅ |
| After a webm upload the UI seeks through it (works around recorded webm with no duration), draws 6 frames into a 3×2 JPEG stamped with times, and POSTs it as the video's frames sheet for agents | ✅ |
| Live refresh doesn't redraw the open panel while its journal box has text or a video is playing; the box is cleared after a successful entry | ✅ |
| Live refresh (every 15 s) while you watch agents write | ✅ |
| Shareable routes (`/p_…`, `/s_…`, `/center`, `/reviews`); closing the panel goes to `/`. Sticky Back/Forward follows browser history and shows the source and direction of explicit post links | ✅ |
| Within the page, return to scroll position, expanded sections, journal draft, post view, galaxy camera, filters, search results and read-only Favorites, History or Decision trail dialogs. Copied URLs open the item without this private reading state | ✅ |
| Galaxy nodes (2D/3D) and internal references share a pointer-transparent preview with a solid black background and contrasting border. It appears above the target, flipping below near the top edge. Pause for an excerpt, rationale and filing context | ✅ |
| Reviews lists dated Current focus entries across projects, due first then upcoming, with project, objective, setter and focus editor. The toolbar count is due reminders; UTC dates never expire knowledge | ✅ |

## Notes
- 3D uses `web/vendor/galaxy3d.bundle.js`: 3d-force-graph and the three.js instance it runs on, bundled by `tools/vendor/build.sh`. The glow sprites share that instance.
- Attachments verified in headless Chromium against a scratch server: image and 404 in a post, paste of a webm into the journal (upload, preview, frames sheet saved), video in the journal after submit, lightbox open/close, a .txt drop refused.
- Verified in headless Chromium: login, 3D and 2D views, a real mouse click selecting a star, fly-to, filter fading, post and subject panels, activity, search, new-post dialog, no console errors.
