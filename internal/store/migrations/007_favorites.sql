CREATE TABLE favorites (
    author_id TEXT NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    post_id   TEXT NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    saved_at  INTEGER NOT NULL,
    PRIMARY KEY (author_id, post_id)
);
CREATE INDEX favorites_post ON favorites(post_id);
