package dev.cheleb.angband.web.personal

import dev.cheleb.angband.web.agent.AgentController
import dev.cheleb.angband.web.angbandapi.{AngbandClient, Preferences}
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.PersonalEndpoint
import dev.cheleb.angband.web.session.{Accounts, Failures, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

/**
 * The user's default credentials and personal secrets, kept by angband-api. A
 * secret's value goes through, to angband-api: nothing here logs it nor keeps
 * it, and no answer has it.
 */
class PersonalController private (sessions: SessionService, angband: AngbandClient) extends BaseController[ZioStreams]:

  private val get: ServerEndpoint[Any, Task] = PersonalEndpoint.get
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          user  <- Accounts.user(session)
          token  = user.token.value
          asked <- (angband.credentials(token) <&> angband.me(token) <&> angband.personalSecrets(token))
                     .mapError(Failures.toBrowser)
          (providers, me, secrets) = asked
        yield Personal(
          AgentController.providers(providers, me),
          secrets.map(s =>
            PersonalSecret(
              s.name,
              s.updatedAt,
              for
                p <- providers
                c <- p.choices
                if c.secret == s.name
              yield s"${p.name}: ${c.name}"
            )
          )
        )).logged("the user's settings")
    )

  private val choose: ServerEndpoint[Any, Task] = PersonalEndpoint.choose
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      defaults =>
        (for
          user <- Accounts.user(session)
          _    <- angband.putPreferences(user.token.value, Preferences(defaults.credentials)).mapError(Failures.toBrowser)
          _    <- ZIO.logInfo(s"default credentials of ${user.id}: ${defaults.credentials.mkString(", ")}")
        yield ()).logged("choosing default credentials")
    )

  private val store: ServerEndpoint[Any, Task] = PersonalEndpoint.store
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, secret) =>
        (for
          user <- Accounts.user(session)
          _    <- angband.storeSecret(user.token.value, name, secret.value).mapError(Failures.toBrowser)
          _    <- ZIO.logInfo(s"personal secret $name: stored by ${user.id}")
        yield ()).logged(s"storing personal secret $name")
    )

  private val forget: ServerEndpoint[Any, Task] = PersonalEndpoint.forget
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          user <- Accounts.user(session)
          _    <- angband.deleteSecret(user.token.value, name).mapError(Failures.toBrowser)
          _    <- ZIO.logInfo(s"personal secret $name: deleted by ${user.id}")
        yield ()).logged(s"deleting personal secret $name")
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(get, choose, store, forget)

object PersonalController:
  def makeZIO: URIO[SessionService & AngbandClient, PersonalController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield PersonalController(sessions, angband)
