package dev.cheleb.angband.web

/**
 * The pages besides the home page: the client's routes. The server answers each
 * with the same index.html, so that a link to one, or a reload, works.
 */
object Pages:
  val register = "register"
  val profile  = "profile"
  val requests = "requests"

  /**
   * The admins': every user.
   */
  val users = "users"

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
   * The admins': the GitHub organizations Angband works in, and
   * `organizations/<owner>`, where GitHub sends the browser back while one is
   * onboarded (step 14e).
   */
  val organizations = "organizations"

  /**
   * The admins': the Anthropic organizations, where Claude's access comes from.
   */
  val anthropic = "anthropic"

  /**
   * The admins': the Google Cloud projects, where Gemini's access comes from.
   */
  val google = "google"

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
      users,
      agentProfiles,
      organizations,
      anthropic,
      google
    )

  /**
   * Those with a page for each name under them.
   */
  val lists: List[String] = List(agents, runs, organizationRuns, organizations)
