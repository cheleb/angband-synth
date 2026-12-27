package dev.cheleb.angband.web.onboarding

import dev.cheleb.angband.web.angbandapi
import dev.cheleb.angband.web.angbandapi.AngbandClient
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.RepositoryEndpoint
import dev.cheleb.angband.web.session.{Accounts, Failures, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

class OnboardingController private (sessions: SessionService, repositories: OnboardingService, angband: AngbandClient)
    extends BaseController[ZioStreams]:

  private val list: ServerEndpoint[Any, Task] = RepositoryEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => repositories.list(session).logged("repositories"))

  private val add: ServerEndpoint[Any, Task] = RepositoryEndpoint.add
    .withSession(sessions)
    .serverLogicRecoverErrors(session => added => repositories.add(session, added).logged("saving a repository"))

  private val change: ServerEndpoint[Any, Task] = RepositoryEndpoint.change
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, settings) => repositories.change(session, id, settings).logged(s"changing repository $id")
    )

  private val up: ServerEndpoint[Any, Task] = RepositoryEndpoint.up
    .withSession(sessions)
    .serverLogicRecoverErrors(session => (id, seen) => repositories.up(session, id, seen).logged(s"repository $id up"))

  private val down: ServerEndpoint[Any, Task] = RepositoryEndpoint.down
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      live => repositories.down(session, live.repository).logged(s"repository ${live.repository} down")
    )

  private val forget: ServerEndpoint[Any, Task] = RepositoryEndpoint.forget
    .withSession(sessions)
    .serverLogicRecoverErrors(session => id => repositories.forget(session, id).logged(s"forgetting repository $id"))

  private val owners: ServerEndpoint[Any, Task] = RepositoryEndpoint.owners
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        Accounts
          .user(session)
          .flatMap(user => angband.owners(user.token.value).mapError(Failures.toBrowser))
          .map(all => Owners(all.owners, all.others))
          .logged("the owners")
    )

  private val ofOwner: ServerEndpoint[Any, Task] = RepositoryEndpoint.ofOwner
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      owner =>
        (OnboardingServiceLive.repositoryName(s"$owner/any") *> Accounts.user(session))
          .flatMap(user => angband.ownerRepositories(user.token.value, owner).mapError(Failures.toBrowser))
          .logged("an organization's repositories")
    )

  private val access: ServerEndpoint[Any, Task] = RepositoryEndpoint.access
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (repository, use, profile) =>
        (for
          name         <- OnboardingServiceLive.repositoryName(repository)
          (owner, repo) = OnboardingServiceLive.ownerAndName(name)
          user         <- Accounts.user(session)
          asked         = use match
                    case RepositoryUse.Agent       => angbandapi.RepositoryUse.Agent
                    case RepositoryUse.Declaration => angbandapi.RepositoryUse.Declaration
          full <- angband.repositoryAccess(user.token.value, owner, repo, asked, profile).mapError(Failures.toBrowser)
        yield LiveRepository(full)).logged("the access to a repository")
    )

  private val profiles: ServerEndpoint[Any, Task] = RepositoryEndpoint.profiles
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        Accounts
          .user(session)
          .flatMap(user => angband.profiles(user.token.value).mapError(Failures.toBrowser))
          .map(_.profiles.map(_.name))
          .logged("profiles")
    )

  override val routes: List[ServerEndpoint[Any, Task]] =
    List(list, add, change, up, down, forget, owners, ofOwner, access, profiles)

object OnboardingController:
  def makeZIO: URIO[SessionService & OnboardingService & AngbandClient, OnboardingController] =
    for
      sessions     <- ZIO.service[SessionService]
      repositories <- ZIO.service[OnboardingService]
      angband      <- ZIO.service[AngbandClient]
    yield OnboardingController(sessions, repositories, angband)
