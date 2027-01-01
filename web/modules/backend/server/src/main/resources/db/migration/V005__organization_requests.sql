-- Who asks to onboard a GitHub organization they own (plans/organization-requests.md). A row is what waits for an admin,
-- or a refusal its person hasn't dismissed: once accepted it goes, and the cluster's GitHubInstallation says the rest.
-- Nothing here gives a right.
CREATE TABLE organization_requests(
    id uuid PRIMARY KEY,
    owner text NOT NULL, -- the organization, as GitHub spells it
    asked_by uuid NOT NULL, -- their Angband id
    github text NOT NULL,
    message text CHECK (length(message) <= 500),
    verified boolean NOT NULL, -- GitHub said they own it; false: GitHub couldn't say
    requested_at timestamptz NOT NULL,
    refused_at timestamptz,
    refused_by uuid, -- the admin's Angband id
    reason text,
    CHECK ((refused_at IS NULL) = (refused_by IS NULL)),
    CHECK (reason IS NULL OR refused_at IS NOT NULL)
);

-- GitHub's names ignore case. One each, and only one person waits for an organization.
CREATE UNIQUE INDEX organization_requests_once_each ON organization_requests (asked_by, lower(owner));
CREATE UNIQUE INDEX organization_requests_one_waits ON organization_requests (lower(owner)) WHERE refused_at IS NULL;
