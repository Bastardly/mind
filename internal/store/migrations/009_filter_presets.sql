CREATE TABLE filter_presets (
    author_id TEXT NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    name      TEXT NOT NULL,
    settings  TEXT NOT NULL,
    PRIMARY KEY (author_id, name)
);
