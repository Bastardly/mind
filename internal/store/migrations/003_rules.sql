-- The user's rules for agents, shown on the galaxy's Center and given to every agent first
-- (in orient and the MCP instructions). Only the human user writes them.
CREATE TABLE rules (
    id          TEXT PRIMARY KEY,
    body        TEXT NOT NULL,
    created_by  TEXT NOT NULL REFERENCES authors(id),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
