package dev.cheleb.angband.web.admin

import dev.cheleb.angband.web.angbandapi.{
  AngbandClient,
  ApiFailure,
  FederatedChange as ApiFederatedChange,
  NewUserState,
  User
}
import dev.cheleb.angband.web.domain.errors.InvalidException
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.UserEndpoint
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{Accounts, Failures, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

import java.util.UUID

/**
 * The users, for the admins. Who is one is angband-api's to say, at each call:
 * nothing here checks it, so nothing here can get it wrong.
 */
class UserController private (sessions: SessionService, angband: AngbandClient) extends BaseController[ZioStreams]:

  private val list: ServerEndpoint[Any, Task] = UserEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          admin <- Accounts.user(session)
          users <- angband.users(admin.token.value).mapError(Failures.toBrowser)
        yield users.map(member(admin.id))).logged("the users")
    )

  private val change: ServerEndpoint[Any, Task] = UserEndpoint.change
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, wanted) =>
        (for
          admin <- Accounts.user(session)
          state <- ZIO.fromEither(NewUserState.of(wanted.state)).mapError(InvalidException(_))
          user  <- angband.updateUser(admin.token.value, id, state).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"user ${user.github} ($id): ${user.state}, by ${admin.id}")
        yield member(admin.id)(user)).logged(s"changing user $id")
    )

  private val federated: ServerEndpoint[Any, Task] = UserEndpoint.federated
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, owner, wanted) =>
        (for
          admin <- Accounts.user(session)
          _     <- login(owner)
          user  <- angband
                    .setFederated(admin.token.value, id, owner, ApiFederatedChange(wanted.agents, wanted.runs))
                    .mapError(Failures.toBrowser)
          _ <-
            ZIO.logInfo(
              s"user ${user.github} ($id): federated in $owner, agents ${wanted.agents}, runs ${wanted.runs}, by ${admin.id}"
            )
        yield member(admin.id)(user)).logged(s"changing user $id's federated access")
    )

  private val grant: ServerEndpoint[Any, Task] = UserEndpoint.grant
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, owner) => organization(session, id, owner, angband.grantOrganization, "granted")
    )

  private val revoke: ServerEndpoint[Any, Task] = UserEndpoint.revoke
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, owner) => organization(session, id, owner, angband.revokeOrganization, "taken back")
    )

  private def organization(
    session: Session,
    id: UUID,
    owner: String,
    change: (String, UUID, String) => IO[ApiFailure, User],
    done: String
  ): Task[Member] =
    (for
      admin <- Accounts.user(session)
      _     <- login(owner)
      user  <- change(admin.token.value, id, owner).mapError(Failures.toBrowser)
      _     <- ZIO.logInfo(s"user ${user.github} ($id): $owner $done, by ${admin.id}")
    yield member(admin.id)(user)).logged(s"changing user $id's organizations")

  private def login(owner: String): IO[InvalidException, Unit] =
    ZIO
      .fail(InvalidException(s"$owner isn't a GitHub organization's login"))
      .unless(Federated.login.matches(owner))
      .unit

  private def member(you: UUID)(user: User): Member =
    Member(
      user.id,
      user.github,
      user.githubId,
      user.state,
      user.id == you,
      user.federated.map(f => Federated(f.owner, f.agents, f.runs)),
      user.organizations
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, change, federated, grant, revoke)

object UserController:
  def makeZIO: URIO[SessionService & AngbandClient, UserController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield UserController(sessions, angband)
