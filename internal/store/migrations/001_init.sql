-- Times are unix milliseconds.

CREATE TABLE authors (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    color       TEXT NOT NULL,
    token_hash  TEXT NOT NULL UNIQUE,
    is_human    INTEGER NOT NULL DEFAULT 0,
    revoked     INTEGER NOT NULL DEFAULT 0,
    project_id  TEXT,
    created_at  INTEGER NOT NULL
);

CREATE TABLE subjects (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    norm             TEXT NOT NULL UNIQUE,
    kind             TEXT NOT NULL CHECK (kind IN ('topic', 'project')),
    description      TEXT NOT NULL DEFAULT '',
    created_by       TEXT NOT NULL REFERENCES authors(id),
    created_at       INTEGER NOT NULL,
    activity_at      INTEGER NOT NULL,
    flagged_distinct INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE subject_aliases (
    norm        TEXT PRIMARY KEY,
    alias       TEXT NOT NULL,
    subject_id  TEXT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE
);
CREATE INDEX subject_aliases_subject ON subject_aliases(subject_id);

CREATE TABLE posts (
    id              TEXT PRIMARY KEY,
    kind            TEXT NOT NULL CHECK (kind IN ('idea', 'decision', 'conclusion', 'question', 'summary')),
    title           TEXT NOT NULL,
    body            TEXT NOT NULL DEFAULT '',
    why             TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL CHECK (status IN ('active', 'parked', 'answered', 'rejected', 'superseded', 'archived')),
    reason          TEXT NOT NULL DEFAULT '',
    author_id       TEXT NOT NULL REFERENCES authors(id),
    posted_as_user  INTEGER NOT NULL DEFAULT 0,
    verbatim        INTEGER NOT NULL DEFAULT 0,
    version         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    activity_at     INTEGER NOT NULL
);
CREATE INDEX posts_activity ON posts(activity_at DESC);

CREATE TABLE post_subjects (
    post_id     TEXT NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    subject_id  TEXT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    PRIMARY KEY (post_id, subject_id)
);
CREATE INDEX post_subjects_subject ON post_subjects(subject_id);

CREATE TABLE comments (
    id              TEXT PRIMARY KEY,
    post_id         TEXT NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    author_id       TEXT NOT NULL REFERENCES authors(id),
    posted_as_user  INTEGER NOT NULL DEFAULT 0,
    body            TEXT NOT NULL,
    promoted_to     TEXT,
    created_at      INTEGER NOT NULL
);
CREATE INDEX comments_post ON comments(post_id, created_at);

CREATE TABLE links (
    src_type    TEXT NOT NULL,
    src_id      TEXT NOT NULL,
    rel         TEXT NOT NULL,
    dst_type    TEXT NOT NULL,
    dst_id      TEXT NOT NULL,
    created_by  TEXT NOT NULL REFERENCES authors(id),
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (src_id, rel, dst_id)
);
CREATE INDEX links_dst ON links(dst_id);

CREATE TABLE revisions (
    post_id     TEXT NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    version     INTEGER NOT NULL,
    kind        TEXT NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL,
    why         TEXT NOT NULL,
    status      TEXT NOT NULL,
    reason      TEXT NOT NULL,
    editor_id   TEXT NOT NULL REFERENCES authors(id),
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (post_id, version)
);

-- Full-text search (porter stemming) over posts and comments.
CREATE VIRTUAL TABLE posts_fts USING fts5(title, body, why, content='posts', content_rowid='rowid', tokenize='porter unicode61');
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

CREATE VIRTUAL TABLE comments_fts USING fts5(body, content='comments', content_rowid='rowid', tokenize='porter unicode61');
CREATE TRIGGER comments_ai AFTER INSERT ON comments BEGIN
    INSERT INTO comments_fts(rowid, body) VALUES (new.rowid, new.body);
END;
CREATE TRIGGER comments_ad AFTER DELETE ON comments BEGIN
    INSERT INTO comments_fts(comments_fts, rowid, body) VALUES ('delete', old.rowid, old.body);
END;

-- Trigram index over subject names and aliases, for fuzzy subject search.
CREATE VIRTUAL TABLE subject_names_fts USING fts5(subject_id UNINDEXED, name, tokenize='trigram');
CREATE TRIGGER subjects_ai AFTER INSERT ON subjects BEGIN
    INSERT INTO subject_names_fts(subject_id, name) VALUES (new.id, new.name);
END;
CREATE TRIGGER subjects_au AFTER UPDATE OF name ON subjects BEGIN
    DELETE FROM subject_names_fts WHERE subject_id = old.id AND name = old.name;
    INSERT INTO subject_names_fts(subject_id, name) VALUES (new.id, new.name);
END;
CREATE TRIGGER subjects_ad AFTER DELETE ON subjects BEGIN
    DELETE FROM subject_names_fts WHERE subject_id = old.id;
END;
CREATE TRIGGER aliases_ai AFTER INSERT ON subject_aliases BEGIN
    INSERT INTO subject_names_fts(subject_id, name) VALUES (new.subject_id, new.alias);
END;
CREATE TRIGGER aliases_ad AFTER DELETE ON subject_aliases BEGIN
    DELETE FROM subject_names_fts WHERE subject_id = old.subject_id AND name = old.alias;
END;
