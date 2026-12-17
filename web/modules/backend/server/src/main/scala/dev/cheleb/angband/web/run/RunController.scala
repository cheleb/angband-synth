package dev.cheleb.angband.web.run

import dev.cheleb.angband.web.angbandapi.{AngbandClient, ApiFailure}
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.session.{Accounts, Failures, LiveEvents, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import io.scalaland.chimney.dsl.*
import sttp.capabilities.zio.ZioStreams
import sttp.model.sse.ServerSentEvent
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import zio.*
import zio.json.*
import zio.stream.{Stream, ZStream}

import java.nio.charset.StandardCharsets.UTF_8

/**
 * The user's runs. Like the agents', whose they are is angband-api's to decide.
 */
class RunController private (sessions: SessionService, angband: AngbandClient) extends BaseController[ZioStreams]:

  import RunController.*

  private val list: ServerEndpoint[Any, Task] = RunEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        Accounts
          .user(session)
          .flatMap(user => angband.runs(user.token.value).mapError(Failures.toBrowser))
          .map(_.map(_.transformInto[Run]))
          .logged("the runs")
    )

  private val one: ServerEndpoint[Any, Task] = RunEndpoint.one
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        Accounts
          .user(session)
          .flatMap(user => angband.run(user.token.value, name).mapError(Failures.toBrowser))
          .map(_.transformInto[Run])
          .logged(s"run $name")
    )

  private val output: ServerEndpoint[ZioStreams, Task] = RunEndpoint.baseEndpoint
    .tag("runs")
    .name("output")
    .description("What the run writes, from its start, then live until it ends")
    .get
    .in("runs" / RunEndpoint.name / RunEndpoint.output)
    .in(cookie[Option[String]](Cookies.session).schema(_.hidden(true)))
    .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, key) =>
        (for
          user <- Accounts.user(session)
          // Asked first: once a stream has started, the page can't be told why it isn't one.
          _ <- angband.run(user.token.value, name).mapError(Failures.toBrowser)
        yield LiveEvents.serve(s"run $name", sessions, key, events(angband, user.token.value, name)))
          .logged(s"following run $name")
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, one)

  override val streamRoutes: List[ServerEndpoint[ZioStreams, Task]] = List(output)

object RunController:

  /**
   * The output stops a moment before Kubernetes says the run has.
   */
  private val stateLag = Schedule.spaced(500.millis) && Schedule.recurs(10)

  /**
   * Without `end`, the browser opens the stream again: the output was cut, or
   * the run hasn't started. Only the run's state tells a cut from an end, as
   * angband-api's answer stops the same way in both.
   */
  private def events(angband: AngbandClient, token: String, name: String): Stream[ApiFailure, ServerSentEvent] =
    val written = angband
      .followOutput(token, name)
      .groupedWithin(1_000, 200.millis)
      .map(text => event(RunEndpoint.outputEvent, text.mkString.toJson))
      .catchSome {
        case refused @ ApiFailure.Refused(problem) if Set(404, 504)(problem.status) =>
          ZStream
            .fromZIO(ifOver(angband, token, name, OutputEnd(Some("Its output isn't there any more."))))
            .flatMap(_.fold(ZStream.fail(refused))(ZStream.succeed(_)))
      }
    val whole = ZStream
      .fromZIO(
        ifOver(angband, token, name, OutputEnd())
          .repeat(Schedule.recurUntil[Option[ServerSentEvent]](_.isDefined) <* stateLag)
      )
      .collectSome
    (written ++ whole).takeUntil(_.eventType.contains(RunEndpoint.endEvent))

  private def ifOver(
    angband: AngbandClient,
    token: String,
    name: String,
    end: OutputEnd
  ): IO[ApiFailure, Option[ServerSentEvent]] =
    angband
      .run(token, name)
      .map(_.transformInto[Run].over)
      .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.succeed(true) }
      .map(Option.when(_)(event(RunEndpoint.endEvent, end.toJson)))

  private def event(kind: String, json: String) = ServerSentEvent(data = Some(json), eventType = Some(kind))

  def makeZIO: URIO[SessionService & AngbandClient, RunController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield RunController(sessions, angband)
