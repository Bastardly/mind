-- The project a post or journal entry was written from: the project the agent's session passed to
-- orient (or the agent's default project). One agent token serves many repos, so the post's subjects
-- alone don't tell which workspace it came from. NULL for older rows and for the web UI.
ALTER TABLE posts ADD COLUMN origin_project TEXT REFERENCES subjects(id) ON DELETE SET NULL;
ALTER TABLE comments ADD COLUMN origin_project TEXT REFERENCES subjects(id) ON DELETE SET NULL;
