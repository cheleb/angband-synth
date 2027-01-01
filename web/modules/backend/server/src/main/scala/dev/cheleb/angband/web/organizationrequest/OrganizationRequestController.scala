package dev.cheleb.angband.web.organizationrequest

import dev.cheleb.angband.web.account.LoginStarted
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.OrganizationRequestEndpoint
import dev.cheleb.angband.web.session.{SessionService, SessionServiceLive}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import zio.*

class OrganizationRequestController private (sessions: SessionService, requests: OrganizationRequestService)
    extends BaseController[ZioStreams]:

  private val ask: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.ask
    .withSession(sessions)
    .out(setCookie(Cookies.login))
    .serverLogicRecoverErrors(session =>
      wanted =>
        requests
          .start(session, wanted)
          .map(started => (LoginStarted(started.url), Cookies.ofLogin(started.loginKey, SessionServiceLive.loginLasts)))
          .logged("asking for an organization")
    )

  private val waiting: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.waiting
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => requests.waiting(session).logged("the organizations asked for"))

  private val accept: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.accept
    .withSession(sessions)
    .serverLogicRecoverErrors(session => id => requests.accept(session, id).logged(s"accepting request $id"))

  private val refuse: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.refuse
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (id, refusal) => requests.refuse(session, id, refusal).logged(s"refusing request $id")
    )

  private val forget: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.forget
    .withSession(sessions)
    .serverLogicRecoverErrors(session => id => requests.forget(session, id).logged(s"forgetting request $id"))

  private val mine: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.mine
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => requests.mine(session).logged("one's onboardings"))

  private val acceptAgain: ServerEndpoint[Any, Task] = OrganizationRequestEndpoint.acceptAgain
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (owner, onboarder) =>
        requests.acceptAgain(session, owner, onboarder.user).logged(s"accepting $owner's onboarder again")
    )

  override val routes: List[ServerEndpoint[Any, Task]] =
    List(ask, waiting, accept, refuse, forget, mine, acceptAgain)

object OrganizationRequestController:
  def makeZIO: URIO[SessionService & OrganizationRequestService, OrganizationRequestController] =
    for
      sessions <- ZIO.service[SessionService]
      requests <- ZIO.service[OrganizationRequestService]
    yield OrganizationRequestController(sessions, requests)
