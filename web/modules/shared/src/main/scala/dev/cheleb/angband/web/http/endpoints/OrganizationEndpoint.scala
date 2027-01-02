package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.admin.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

/**
 * The GitHub organizations Angband works in, for its admins (step 14e):
 * angband-api refuses anyone else. Onboarding one starts on `onboard/<owner>`,
 * a page of its own; GitHub then sends the browser back to
 * `organizations/<owner>`, whose page calls these.
 */
object OrganizationEndpoint extends BaseEndpoint:

  private val organizations = baseEndpoint.tag("organizations").in(Pages.organizations)

  // A path of their own, as angband-api's: under organizations/, a literal anthropic/ beside organizations/{owner}
  // takes zio-http's routing down the literal branch, which never comes back to {owner} (docs/learnings.md, 100).
  private val anthropics = baseEndpoint.tag("organizations").in("anthropic-organizations")
  private val googles    = baseEndpoint.tag("organizations").in("google-cloud-projects")

  val list: PublicEndpoint[Unit, Throwable, List[GitHubOrganization], Any] = organizations
    .name("organizations")
    .get
    .out(jsonBody[List[GitHubOrganization]])
    .description("Every organization Angband works in (an admin's)")

  val app: PublicEndpoint[(String, GitHubCode), Throwable, GitHubOrganization, Any] = organizations
    .name("keep an organization's App")
    .post
    .in(path[String]("owner") / "app")
    .in(jsonBody[GitHubCode])
    .out(jsonBody[GitHubOrganization])
    .description("GitHub's code for the App it made: angband-api keeps its key in the store (an admin's)")

  val installation: PublicEndpoint[(String, GitHubInstallation), Throwable, GitHubOrganization, Any] = organizations
    .name("say where an organization's App is installed")
    .put
    .in(path[String]("owner") / "installation")
    .in(
      jsonBody[GitHubInstallation].validate(
        Validator.custom(
          i => ValidationResult.validWhen(GitHubOrganization.installationId.matches(i.installationId)),
          Some("GitHub's number")
        )
      )
    )
    .out(jsonBody[GitHubOrganization])
    .description("Where GitHub installed the App; angband-authz checks it (an admin's)")

  val anthropicOrganizations: PublicEndpoint[Unit, Throwable, List[AnthropicOrganization], Any] = anthropics
    .name("anthropic organizations")
    .get
    .out(jsonBody[List[AnthropicOrganization]])
    .description("The Anthropic organizations an organization may be linked to, by name (an admin's)")

  val anthropic: PublicEndpoint[(String, AnthropicChoice), Throwable, GitHubOrganization, Any] = organizations
    .name("link an organization to an Anthropic organization")
    .put
    .in(path[String]("owner") / "anthropic")
    .in(
      jsonBody[AnthropicChoice].validate(
        Validator.custom(
          c => ValidationResult.validWhen(c.name.forall(GitHubOrganization.linkName.matches)),
          Some("an Anthropic organization's name, or none")
        )
      )
    )
    .out(jsonBody[GitHubOrganization])
    .description("Where its Claude access comes from: an Anthropic organization that is ready, or none (an admin's)")

  val addAnthropic: PublicEndpoint[AnthropicNew, Throwable, AnthropicOrganization, Any] = anthropics
    .name("add an Anthropic organization")
    .post
    .in(
      jsonBody[AnthropicNew].validate(
        Validator.custom(
          a => AnthropicNew.problem(a).fold(ValidationResult.Valid)(p => ValidationResult.Invalid(p)),
          Some("its name and IDs")
        )
      )
    )
    .out(jsonBody[AnthropicOrganization])
    .description("Add one whose federation rule trusts this cluster; angband-authz checks it (an admin's)")

  val removeAnthropic: PublicEndpoint[String, Throwable, Unit, Any] = anthropics
    .name("remove an Anthropic organization")
    .delete
    .in(path[String]("name"))
    .description("Remove one added here, that no organization links (an admin's)")

  val googleProjects: PublicEndpoint[Unit, Throwable, List[GoogleProject], Any] = googles
    .name("google cloud projects")
    .get
    .out(jsonBody[List[GoogleProject]])
    .description("The Google Cloud projects an organization may be linked to, by name (an admin's)")

  val google: PublicEndpoint[(String, GoogleChoice), Throwable, GitHubOrganization, Any] = organizations
    .name("link an organization to a Google Cloud project")
    .put
    .in(path[String]("owner") / "google")
    .in(
      jsonBody[GoogleChoice].validate(
        Validator.custom(
          c => ValidationResult.validWhen(c.name.forall(GitHubOrganization.linkName.matches)),
          Some("a Google Cloud project's name, or none")
        )
      )
    )
    .out(jsonBody[GitHubOrganization])
    .description("Where its Gemini access comes from: a Google Cloud project that is ready, or none (an admin's)")

  val addGoogle: PublicEndpoint[GoogleNew, Throwable, GoogleProject, Any] = googles
    .name("add a Google Cloud project")
    .post
    .in(
      jsonBody[GoogleNew].validate(
        Validator.custom(
          p => GoogleNew.problem(p).fold(ValidationResult.Valid)(why => ValidationResult.Invalid(why)),
          Some("its name and IDs")
        )
      )
    )
    .out(jsonBody[GoogleProject])
    .description("Add one whose workload identity pool trusts this cluster; angband-authz checks it (an admin's)")

  val removeGoogle: PublicEndpoint[String, Throwable, Unit, Any] = googles
    .name("remove a Google Cloud project")
    .delete
    .in(path[String]("name"))
    .description("Remove one added here, that no organization links (an admin's)")

  val remove: PublicEndpoint[String, Throwable, Unit, Any] = organizations
    .name("remove an organization")
    .delete
    .in(path[String]("owner"))
    .description("Stop working in an organization onboarded here; its App's key stays in the store (an admin's)")

  val deleteKey: PublicEndpoint[String, Throwable, Unit, Any] = organizations
    .name("delete a removed organization's key")
    .delete
    .in(path[String]("owner") / "key")
    .description("Delete its App's key from the store, for good, once the organization is removed (an admin's)")
