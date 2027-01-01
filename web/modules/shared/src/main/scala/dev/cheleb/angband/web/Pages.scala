package dev.cheleb.angband.web

/**
 * The pages besides the home page: the client's routes. The server answers each
 * with the same index.html, so that a link to one, or a reload, works.
 */
object Pages:
  val register = "register"
  val profile  = "profile"

  /**
   * The admins': what needs them.
   */
  val admin = "admin"

  /**
   * The admins': everyone, those who ask to join first. `requests` was the
   * latter's own page: its address still leads there (plans/admin-ui.md).
   */
  val users    = "users"
  val requests = "requests"

  /**
   * The list, and one agent's page under it: `agents/<name>`.
   */
  val agents = "agents"

  /**
   * The same: the list, and `runs/<name>`.
   */
  val runs = "runs"

  /**
   * The same again, for the admins: the runs that belong to no user.
   */
  val organizationRuns = "organization-runs"

  val repositories = "repositories"

  /**
   * The admins': the profiles agents start with (step 12c).
   */
  val agentProfiles = "agent-profiles"

  /**
   * The admins': the images agents may run (plans/agent-image-list.md).
   */
  val agentImages = "agent-images"

  /**
   * The admins': the GitHub organizations Angband works in, and
   * `organizations/<owner>`, where GitHub sends the browser back while one is
   * onboarded (step 14e).
   */
  val organizations = "organizations"

  /**
   * The admins': the Anthropic organizations and the Google Cloud projects,
   * where the organizations' Claude and Gemini access comes from. They had a
   * page each, whose addresses still lead there.
   */
  val aiProviders = "ai-providers"
  val anthropic   = "anthropic"
  val google      = "google"

  /**
   * The user's own: the organizations they ask to onboard, and
   * `onboardings/<owner>`, where they finish one an admin accepted
   * (plans/organization-requests.md).
   */
  val onboardings = "onboardings"

  /**
   * `onboard/<owner>`: the page that posts Angband's App manifest to GitHub.
   * Not one of the pages above: a document of its own, whose policy lets a form
   * go to GitHub.
   */
  val onboard = "onboard"

  /**
   * The user's own: default credentials and personal secrets.
   */
  val settings = "settings"

  /**
   * A command in an agent: `terminal/<agent>`, in a tab of its own. Not one of
   * the pages above: a document of its own, with its own policy.
   */
  val terminal = "terminal"

  val all: List[String] =
    List(
      register,
      profile,
      requests,
      agents,
      runs,
      organizationRuns,
      repositories,
      settings,
      admin,
      users,
      agentProfiles,
      agentImages,
      organizations,
      onboardings,
      aiProviders,
      anthropic,
      google
    )

  /**
   * Those with a page for each name under them.
   */
  val lists: List[String] = List(agents, runs, organizationRuns, organizations, onboardings)
