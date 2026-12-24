-- A row is what waits: prepared, or changes to something live. It goes once applied (plans/drafts-only.md).
-- started_from: the live settings when the row was begun, to tell when they changed since. Null: nothing was live, or it
-- isn't known (the rows from before): applying over something live then asks first.
ALTER TABLE repositories ADD COLUMN started_from jsonb CHECK (jsonb_typeof(started_from) = 'object');
ALTER TABLE agent_profiles ADD COLUMN started_from jsonb CHECK (jsonb_typeof(started_from) = 'object');
