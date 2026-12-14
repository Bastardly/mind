CREATE TABLE project_focus (
    project_id TEXT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    subject_id TEXT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    author_id TEXT NOT NULL REFERENCES authors(id),
    objective TEXT NOT NULL,
    review_on TEXT NOT NULL,
    PRIMARY KEY (project_id, subject_id)
);

CREATE TABLE shared_pins (
    subject_id TEXT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    post_id TEXT NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    PRIMARY KEY (subject_id, post_id)
);

-- Only hierarchy edges confer membership, including when a topic has multiple parents.
CREATE VIEW project_topics AS
WITH RECURSIVE tree(project_id, subject_id) AS (
    SELECT id, id FROM subjects WHERE kind = 'project'
    UNION
    SELECT tree.project_id, l.src_id FROM tree JOIN links l
        ON l.dst_id = tree.subject_id AND l.rel = 'part_of'
)
SELECT tree.* FROM tree JOIN subjects s ON s.id = tree.subject_id WHERE s.kind = 'topic';

CREATE VIEW pin_targets AS
SELECT subject_id, post_id FROM post_subjects
UNION
SELECT t.project_id, ps.post_id FROM project_topics t JOIN post_subjects ps ON ps.subject_id = t.subject_id;

CREATE TRIGGER retire_pin AFTER UPDATE OF status ON posts
WHEN NEW.status NOT IN ('active','parked')
BEGIN
    DELETE FROM shared_pins WHERE post_id = NEW.id;
END;

-- A removed path retires priorities only if there is no other path to the same project.
CREATE TRIGGER retire_detached_priorities AFTER DELETE ON links
WHEN OLD.rel = 'part_of'
BEGIN
    DELETE FROM project_focus WHERE (project_id, subject_id) NOT IN
        (SELECT project_id, subject_id FROM project_topics);
    DELETE FROM shared_pins WHERE (subject_id, post_id) NOT IN
        (SELECT subject_id, post_id FROM pin_targets);
END;

CREATE TRIGGER retire_detached_pins AFTER DELETE ON post_subjects
BEGIN
    DELETE FROM shared_pins WHERE post_id = OLD.post_id AND subject_id NOT IN
        (SELECT subject_id FROM pin_targets WHERE post_id = OLD.post_id);
END;
