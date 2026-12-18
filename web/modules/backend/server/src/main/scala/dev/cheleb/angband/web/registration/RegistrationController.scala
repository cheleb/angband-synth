package dev.cheleb.angband.web.registration

import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.RegistrationEndpoint
import dev.cheleb.angband.web.session.SessionService
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

class RegistrationController private (sessions: SessionService, registrations: RegistrationService)
    extends BaseController[ZioStreams]:

  private val ask: ServerEndpoint[Any, Task] = RegistrationEndpoint.ask
    .withSession(sessions)
    .serverLogicRecoverErrors(session => request => registrations.ask(session, request).logged("asking to join"))

  private val waiting: ServerEndpoint[Any, Task] = RegistrationEndpoint.waiting
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => registrations.waiting(session).logged("who is waiting"))

  private val approve: ServerEndpoint[Any, Task] = RegistrationEndpoint.approve
    .withSession(sessions)
    .serverLogicRecoverErrors(session => id => registrations.approve(session, id).logged(s"approving $id"))

  private val refuse: ServerEndpoint[Any, Task] = RegistrationEndpoint.refuse
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, refusal) => registrations.refuse(session, id, refusal).logged(s"refusing $id")
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(ask, waiting, approve, refuse)

object RegistrationController:
  def makeZIO: URIO[SessionService & RegistrationService, RegistrationController] =
    for
      sessions      <- ZIO.service[SessionService]
      registrations <- ZIO.service[RegistrationService]
    yield RegistrationController(sessions, registrations)
