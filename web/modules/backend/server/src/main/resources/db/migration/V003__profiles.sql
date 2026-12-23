-- Profiles as admins prepared them (plans/phase-8-api-and-web.md, step 12c). What agents start with is the cluster's
-- Profile objects, through angband-api: nothing here gives a right. The admins share them: one per name.
CREATE TABLE agent_profiles(
    name text PRIMARY KEY,
    settings jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object'),
    saved_by uuid NOT NULL, -- their Angband id: who saved it last
    saved_at timestamptz NOT NULL,
    changed_at timestamptz NOT NULL
);
