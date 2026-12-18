package dev.cheleb.angband.web.agent

import dev.cheleb.angband.web.angbandapi.{AngbandClient, CredentialProvider, Me}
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
class AgentController private (sessions: SessionService, starts: StartService, angband: AngbandClient)
    extends BaseController[ZioStreams]:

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

  private val choices: ServerEndpoint[Any, Task] = AgentEndpoint.choices
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          user  <- Accounts.user(session)
          token  = user.token.value
          asked <- (angband.profiles(token) <&> angband.credentials(token) <&> angband.me(token))
                     .mapError(Failures.toBrowser)
          (profiles, providers, me) = asked
        yield StartChoices(
          profiles.default,
          profiles.profiles.map(_.transformInto[Profile]),
          AgentController.providers(providers, me)
        )).logged("what an agent may be started with")
    )

  private val begin: ServerEndpoint[Any, Task] = AgentEndpoint.begin
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, wanted) => starts.start(session, name, wanted).logged(s"starting agent $name")
    )

  private val extend: ServerEndpoint[Any, Task] = AgentEndpoint.extend
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, extension) =>
        Accounts
          .user(session)
          .flatMap(user =>
            angband.extendAgent(user.token.value, name, extension.ttlSeconds).mapError(Failures.toBrowser)
          )
          .map(Expiry(_))
          .logged(s"extending agent $name")
    )

  private val stop: ServerEndpoint[Any, Task] = AgentEndpoint.stop
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, keepWorkspace) =>
        (for
          user <- Accounts.user(session)
          _    <- angband.stopAgent(user.token.value, name, keepWorkspace).mapError(Failures.toBrowser)
          _    <- starts.abandon(user.id, name)
          _    <- ZIO.logInfo(
                 s"agent $name: stopped by ${user.id}, its workspace ${if keepWorkspace then "kept" else "deleted"}"
               )
        yield ()).logged(s"stopping agent $name")
    )

  /**
   * For any name, with or without a start: they only ever see their own.
   */
  private val followStart: ServerEndpoint[ZioStreams, Task] = AgentEndpoint.baseEndpoint
    .tag("agents")
    .name("start, live")
    .description("The agent's start, if one goes on or just ended: its steps so far, then at each change")
    .get
    .in("agents" / AgentEndpoint.name / AgentEndpoint.start)
    .in(cookie[Option[String]](Cookies.session).schema(_.hidden(true)))
    .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, key) =>
        Accounts
          .user(session)
          .map(user =>
            LiveEvents.serve(
              s"the start of $name",
              sessions,
              key,
              starts
                .follow(user.id, name)
                .map(start => ServerSentEvent(Some(start.toJson), Some(AgentEndpoint.startEvent)))
            )
          )
          .logged(s"following the start of $name")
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

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, one, choices, begin, extend, stop)

  override val streamRoutes: List[ServerEndpoint[ZioStreams, Task]] = List(decisions, followStart)

object AgentController:

  /**
   * Each with what the user chose, or else the cluster's default.
   */
  def providers(all: List[CredentialProvider], me: Me): List[Provider] =
    all.map(p =>
      Provider(
        p.name,
        me.preferences.credentials.get(p.name).filter(c => p.choices.exists(_.name == c)).getOrElse(p.default),
        p.choices.map(c => Choice(c.name, c.secret, c.hosts, c.personal.contains(true)))
      )
    )

  private def event(d: dev.cheleb.angband.web.angbandapi.Decision): ServerSentEvent =
    ServerSentEvent(
      data = Some(d.transformInto[Decision].toJson),
      eventType = Some(AgentEndpoint.decisionEvent),
      id = Some(d.time.toString)
    )

  def makeZIO: URIO[SessionService & StartService & AngbandClient, AgentController] =
    for
      sessions <- ZIO.service[SessionService]
      starts   <- ZIO.service[StartService]
      angband  <- ZIO.service[AngbandClient]
    yield AgentController(sessions, starts, angband)
