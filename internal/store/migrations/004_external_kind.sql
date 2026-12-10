-- Add post kind 'external': facts from outside that frame a subject (a law change, a third-party API change).
-- Same rebuild as 002: SQLite can't alter CHECK constraints, and rowids are kept because posts_fts is an
-- external-content FTS table keyed on posts.rowid. The migrator disables foreign keys around this.

CREATE TABLE posts_new (
    id              TEXT PRIMARY KEY,
    kind            TEXT NOT NULL CHECK (kind IN ('idea', 'decision', 'conclusion', 'question', 'issue', 'summary', 'external')),
    title           TEXT NOT NULL,
    body            TEXT NOT NULL DEFAULT '',
    why             TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL CHECK (status IN ('active', 'parked', 'answered', 'resolved', 'rejected', 'superseded', 'archived')),
    reason          TEXT NOT NULL DEFAULT '',
    author_id       TEXT NOT NULL REFERENCES authors(id),
    posted_as_user  INTEGER NOT NULL DEFAULT 0,
    verbatim        INTEGER NOT NULL DEFAULT 0,
    version         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    activity_at     INTEGER NOT NULL
);

INSERT INTO posts_new (rowid, id, kind, title, body, why, status, reason, author_id, posted_as_user, verbatim, version, created_at, updated_at, activity_at)
    SELECT rowid, id, kind, title, body, why, status, reason, author_id, posted_as_user, verbatim, version, created_at, updated_at, activity_at FROM posts;

DROP TABLE posts; -- also drops its triggers and index
ALTER TABLE posts_new RENAME TO posts;

CREATE INDEX posts_activity ON posts(activity_at DESC);

CREATE TRIGGER posts_ai AFTER INSERT ON posts BEGIN
    INSERT INTO posts_fts(rowid, title, body, why) VALUES (new.rowid, new.title, new.body, new.why);
END;
CREATE TRIGGER posts_ad AFTER DELETE ON posts BEGIN
    INSERT INTO posts_fts(posts_fts, rowid, title, body, why) VALUES ('delete', old.rowid, old.title, old.body, old.why);
END;
CREATE TRIGGER posts_au AFTER UPDATE OF title, body, why ON posts BEGIN
    INSERT INTO posts_fts(posts_fts, rowid, title, body, why) VALUES ('delete', old.rowid, old.title, old.body, old.why);
    INSERT INTO posts_fts(rowid, title, body, why) VALUES (new.rowid, new.title, new.body, new.why);
END;
