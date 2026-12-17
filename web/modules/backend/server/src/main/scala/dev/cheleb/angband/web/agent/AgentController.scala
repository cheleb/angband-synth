package dev.cheleb.angband.web.agent

import dev.cheleb.angband.web.angbandapi.AngbandClient
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.angband.web.session.{Accounts, Failures, LiveEvents, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import io.scalaland.chimney.dsl.*
import sttp.capabilities.zio.ZioStreams
import sttp.model.sse.ServerSentEvent
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import zio.*
import zio.json.*

import java.nio.charset.StandardCharsets.UTF_8
import java.time.OffsetDateTime

/**
 * The user's agents. angband-api answers for them alone: whose agents they are
 * isn't decided here.
 */
class AgentController private (sessions: SessionService, angband: AngbandClient) extends BaseController[ZioStreams]:

  import AgentController.*

  private val list: ServerEndpoint[Any, Task] = AgentEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        Accounts
          .user(session)
          .flatMap(user => angband.agents(user.token.value).mapError(Failures.toBrowser))
          .map(_.map(_.transformInto[Agent]))
          .logged("the agents")
    )

  private val one: ServerEndpoint[Any, Task] = AgentEndpoint.one
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        Accounts
          .user(session)
          .flatMap(user => angband.agent(user.token.value, name).mapError(Failures.toBrowser))
          .map(_.transformInto[Agent])
          .logged(s"agent $name")
    )

  /**
   * The browser opens the stream again by itself when it ends, and says where
   * it was (`Last-Event-ID`): our events' ids are the decisions' times.
   */
  private val decisions: ServerEndpoint[ZioStreams, Task] = AgentEndpoint.baseEndpoint
    .tag("agents")
    .name("decisions")
    .description("What the gateway decided for the agent's requests: the last ten minutes, then live")
    .get
    .in("agents" / AgentEndpoint.name / AgentEndpoint.decisions)
    .in(header[Option[OffsetDateTime]]("Last-Event-ID"))
    .in(cookie[Option[String]](Cookies.session).schema(_.hidden(true)))
    .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, last, key) =>
        (for
          user <- Accounts.user(session)
          // Asked first: once a stream has started, the page can't be told why it isn't one.
          _        <- angband.agent(user.token.value, name).mapError(Failures.toBrowser)
          decisions = angband.followDecisions(user.token.value, name, last).map(event)
        yield LiveEvents.serve(s"agent $name", sessions, key, decisions))
          .logged(s"following $name")
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, one)

  override val streamRoutes: List[ServerEndpoint[ZioStreams, Task]] = List(decisions)

object AgentController:

  private def event(d: dev.cheleb.angband.web.angbandapi.Decision): ServerSentEvent =
    ServerSentEvent(
      data = Some(d.transformInto[Decision].toJson),
      eventType = Some(AgentEndpoint.decisionEvent),
      id = Some(d.time.toString)
    )

  def makeZIO: URIO[SessionService & AngbandClient, AgentController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield AgentController(sessions, angband)
