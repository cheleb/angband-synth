package dev.cheleb.angband.web.admin

import dev.cheleb.angband.web.angbandapi
import dev.cheleb.angband.web.angbandapi.{
  AngbandClient,
  AnthropicOrganizationNew,
  GoogleCloudProject,
  GoogleCloudProjectNew,
  Organization,
  OrganizationApp
}
import dev.cheleb.angband.web.domain.errors.InvalidException
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.OrganizationEndpoint
import dev.cheleb.angband.web.session.{Accounts, Failures, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

/**
 * The GitHub organizations, for the admins (step 14e). Who is one is
 * angband-api's to say, at each call. The App's key never comes here: GitHub's
 * code goes to angband-api, which exchanges it.
 */
class OrganizationController private (sessions: SessionService, angband: AngbandClient)
    extends BaseController[ZioStreams]:

  private val list: ServerEndpoint[Any, Task] = OrganizationEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          admin <- Accounts.user(session)
          l     <- angband.organizations(admin.token.value).mapError(Failures.toBrowser)
        yield l.map(OrganizationController.view)).logged("the organizations")
    )

  private val app: ServerEndpoint[Any, Task] = OrganizationEndpoint.app
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (owner, got) =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          o     <- angband
                 .finishOrganizationApp(admin.token.value, owner, OrganizationApp(got.code, got.state))
                 .mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"organization $owner: its App kept, by ${admin.id}")
        yield OrganizationController.view(o)).logged(s"keeping $owner's App")
    )

  private val installation: ServerEndpoint[Any, Task] = OrganizationEndpoint.installation
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (owner, in) =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          o     <- angband
                 .setOrganizationInstallation(admin.token.value, owner, in.installationId)
                 .mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"organization $owner: installation ${in.installationId}, by ${admin.id}")
        yield OrganizationController.view(o)).logged(s"setting $owner's installation")
    )

  private val remove: ServerEndpoint[Any, Task] = OrganizationEndpoint.remove
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      owner =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          _     <- angband.removeOrganization(admin.token.value, owner).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"organization $owner: removed, by ${admin.id}")
        yield ()).logged(s"removing $owner")
    )

  private val deleteKey: ServerEndpoint[Any, Task] = OrganizationEndpoint.deleteKey
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      owner =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          _     <- angband.deleteOrganizationKey(admin.token.value, owner).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"organization $owner: its App's key deleted, by ${admin.id}")
        yield ()).logged(s"deleting $owner's key")
    )

  private val anthropicOrganizations: ServerEndpoint[Any, Task] = OrganizationEndpoint.anthropicOrganizations
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          admin <- Accounts.user(session)
          l     <- angband.anthropicOrganizations(admin.token.value).mapError(Failures.toBrowser)
        yield l.map(OrganizationController.view)).logged("the Anthropic organizations")
    )

  private val addAnthropic: ServerEndpoint[Any, Task] = OrganizationEndpoint.addAnthropic
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      add =>
        (for
          admin <- Accounts.user(session)
          a     <- angband
                 .addAnthropicOrganization(
                   admin.token.value,
                   AnthropicOrganizationNew(
                     add.name,
                     add.organizationId,
                     add.federationRuleId,
                     add.workspaceId,
                     add.serviceAccountId
                   )
                 )
                 .mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"Anthropic organization ${add.name}: added, by ${admin.id}")
        yield OrganizationController.view(a)).logged(s"adding the Anthropic organization ${add.name}")
    )

  private val removeAnthropic: ServerEndpoint[Any, Task] = OrganizationEndpoint.removeAnthropic
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          admin <- Accounts.user(session)
          _     <- ZIO.unless(GitHubOrganization.linkName.matches(name))(
                 ZIO.fail(InvalidException(s"$name isn't an Anthropic organization's name"))
               )
          _ <- angband.removeAnthropicOrganization(admin.token.value, name).mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"Anthropic organization $name: removed, by ${admin.id}")
        yield ()).logged(s"removing the Anthropic organization $name")
    )

  private val anthropic: ServerEndpoint[Any, Task] = OrganizationEndpoint.anthropic
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (owner, choice) =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          o     <- angband.setOrganizationAnthropic(admin.token.value, owner, choice.name).mapError(Failures.toBrowser)
          _     <-
            ZIO.logInfo(s"organization $owner: Anthropic organization ${choice.name.getOrElse("none")}, by ${admin.id}")
        yield OrganizationController.view(o)).logged(s"linking $owner to an Anthropic organization")
    )

  private val googleProjects: ServerEndpoint[Any, Task] = OrganizationEndpoint.googleProjects
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          admin <- Accounts.user(session)
          l     <- angband.googleCloudProjects(admin.token.value).mapError(Failures.toBrowser)
        yield l.map(OrganizationController.view)).logged("the Google Cloud projects")
    )

  private val addGoogle: ServerEndpoint[Any, Task] = OrganizationEndpoint.addGoogle
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      add =>
        (for
          admin <- Accounts.user(session)
          p     <- angband
                 .addGoogleCloudProject(
                   admin.token.value,
                   GoogleCloudProjectNew(add.name, add.projectId, add.projectNumber, add.pool, add.provider)
                 )
                 .mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"Google Cloud project ${add.name}: added, by ${admin.id}")
        yield OrganizationController.view(p)).logged(s"adding the Google Cloud project ${add.name}")
    )

  private val removeGoogle: ServerEndpoint[Any, Task] = OrganizationEndpoint.removeGoogle
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          admin <- Accounts.user(session)
          _     <- ZIO.unless(GitHubOrganization.linkName.matches(name))(
                 ZIO.fail(InvalidException(s"$name isn't a Google Cloud project's name"))
               )
          _ <- angband.removeGoogleCloudProject(admin.token.value, name).mapError(Failures.toBrowser)
          _ <- ZIO.logInfo(s"Google Cloud project $name: removed, by ${admin.id}")
        yield ()).logged(s"removing the Google Cloud project $name")
    )

  private val google: ServerEndpoint[Any, Task] = OrganizationEndpoint.google
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (owner, choice) =>
        (for
          admin <- Accounts.user(session)
          _     <- OrganizationController.login(owner)
          o     <- angband.setOrganizationGoogle(admin.token.value, owner, choice.name).mapError(Failures.toBrowser)
          _     <-
            ZIO.logInfo(s"organization $owner: Google Cloud project ${choice.name.getOrElse("none")}, by ${admin.id}")
        yield OrganizationController.view(o)).logged(s"linking $owner to a Google Cloud project")
    )

  override val routes: List[ServerEndpoint[Any, Task]] =
    List(
      list,
      anthropicOrganizations,
      addAnthropic,
      removeAnthropic,
      googleProjects,
      addGoogle,
      removeGoogle,
      app,
      installation,
      anthropic,
      google,
      remove,
      deleteKey
    )

object OrganizationController:

  /**
   * A GitHub login, as angband-api takes it.
   */
  val loginPattern = "^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$".r

  def login(owner: String): IO[InvalidException, Unit] =
    ZIO
      .unless(loginPattern.matches(owner))(ZIO.fail(InvalidException(s"$owner isn't a GitHub organization's login")))
      .unit

  def view(o: Organization): GitHubOrganization =
    GitHubOrganization(
      o.owner,
      o.managed,
      o.state,
      o.detail,
      o.app,
      o.installationId,
      o.installUrl,
      o.anthropic.map(l => AnthropicLink(l.name, l.state, l.detail)),
      o.google.map(l => GoogleLink(l.name, l.state, l.detail)),
      o.onboarder,
      o.expiresAt
    )

  def view(a: angbandapi.AnthropicOrganization): AnthropicOrganization =
    AnthropicOrganization(a.name, a.state, a.detail, a.managed, a.linkedBy)

  def view(p: GoogleCloudProject): GoogleProject =
    GoogleProject(p.name, p.state, p.detail, p.managed, p.linkedBy)

  def makeZIO: URIO[SessionService & AngbandClient, OrganizationController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield OrganizationController(sessions, angband)
