-- Repositories as people prepared them (plans/phase-8-api-and-web.md, step 10b). What runs is the cluster's Repository
-- objects, through angband-api: nothing here gives a right, or starts anything.
CREATE TABLE repositories(
    id uuid PRIMARY KEY,
    repository text NOT NULL, -- owner/repo
    profile text,
    triggers jsonb NOT NULL CHECK (jsonb_typeof(triggers) = 'array'),
    added_by uuid NOT NULL, -- their Angband id
    added_at timestamptz NOT NULL,
    changed_at timestamptz NOT NULL
);

-- One each: GitHub's names ignore case.
CREATE UNIQUE INDEX repositories_once_each ON repositories (added_by, lower(repository));
