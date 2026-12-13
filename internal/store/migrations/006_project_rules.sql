-- Project rules: a rule can belong to a project (subject_id) instead of being global (NULL).
-- section 'setup' holds how the project is built and run on this machine (tooling, environment);
-- 'rule' is behaviour. Order for agents: global rules > project rules and setup > built-in guide.
ALTER TABLE rules ADD COLUMN subject_id TEXT REFERENCES subjects(id) ON DELETE CASCADE;
ALTER TABLE rules ADD COLUMN section TEXT NOT NULL DEFAULT 'rule' CHECK (section IN ('rule', 'setup'));
CREATE INDEX rules_subject ON rules(subject_id);
