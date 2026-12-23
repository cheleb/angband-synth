-- Who asked to join (plans/phase-8-api-and-web.md, decision 29). Not the users: those are angband-api's.
CREATE TABLE registrations(
    github_id bigint PRIMARY KEY,
    github text NOT NULL,
    message text CHECK (length(message) <= 500),
    state text NOT NULL CHECK (state IN ('waiting', 'approved', 'refused')),
    requested_at timestamptz NOT NULL,
    decided_at timestamptz,
    decided_by uuid, -- the admin's Angband id
    reason text,
    CHECK ((state = 'waiting') = (decided_at IS NULL)),
    CHECK ((decided_at IS NULL) = (decided_by IS NULL))
);
