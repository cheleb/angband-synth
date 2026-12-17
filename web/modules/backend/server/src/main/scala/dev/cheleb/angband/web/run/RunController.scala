package dev.cheleb.angband.web.run

import dev.cheleb.angband.web.angbandapi.{AngbandClient, ApiFailure, RunOwner as ApiOwner}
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
 * The runs, the user's and the organization's. Like the agents', who may see
 * them is angband-api's to decide: it refuses the organization's to anyone but
 * an admin.
 */
class RunController private (sessions: SessionService, angband: AngbandClient) extends BaseController[ZioStreams]:

  import RunController.*

  private def list(owner: RunOwner): ServerEndpoint[Any, Task] = RunEndpoint
    .list(owner)
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        Accounts
          .user(session)
          .flatMap(user => angband.runs(user.token.value, owner.transformInto[ApiOwner]).mapError(Failures.toBrowser))
          .map(_.map(_.transformInto[Run]))
          .logged(owner.path)
    )

  private def one(owner: RunOwner): ServerEndpoint[Any, Task] = RunEndpoint
    .one(owner)
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        Accounts
          .user(session)
          .flatMap(user =>
            angband.run(user.token.value, owner.transformInto[ApiOwner], name).mapError(Failures.toBrowser)
          )
          .map(_.transformInto[Run])
          .logged(s"run $name")
    )

  private val stop: ServerEndpoint[Any, Task] = RunEndpoint.stop
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          user <- Accounts.user(session)
          _    <- angband.stopRun(user.token.value, name).mapError(Failures.toBrowser)
          _    <- ZIO.logInfo(s"run $name: stopped or removed by ${user.id}")
        yield ()).logged(s"stopping run $name")
    )

  private def output(owner: RunOwner): ServerEndpoint[ZioStreams, Task] = RunEndpoint.baseEndpoint
    .tag("runs")
    .name(s"${owner.path}: output")
    .description("What the run writes, from its start, then live until it ends")
    .get
    .in(owner.path / RunEndpoint.name / RunEndpoint.output)
    .in(cookie[Option[String]](Cookies.session).schema(_.hidden(true)))
    .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, key) =>
        (for
          user <- Accounts.user(session)
          // Asked first: once a stream has started, the page can't be told why it isn't one.
          _ <- angband.run(user.token.value, owner.transformInto[ApiOwner], name).mapError(Failures.toBrowser)
        yield LiveEvents
          .serve(s"run $name", sessions, key, events(angband, user.token.value, owner.transformInto[ApiOwner], name)))
          .logged(s"following run $name")
    )

  override val routes: List[ServerEndpoint[Any, Task]] =
    RunOwner.values.toList.flatMap(owner => List(list(owner), one(owner))) :+ stop

  override val streamRoutes: List[ServerEndpoint[ZioStreams, Task]] = RunOwner.values.toList.map(output)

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
  private def events(
    angband: AngbandClient,
    token: String,
    owner: ApiOwner,
    name: String
  ): Stream[ApiFailure, ServerSentEvent] =
    val written = angband
      .followOutput(token, owner, name)
      .groupedWithin(1_000, 200.millis)
      .map(text => event(RunEndpoint.outputEvent, text.mkString.toJson))
      .catchSome {
        case refused @ ApiFailure.Refused(problem) if Set(404, 504)(problem.status) =>
          ZStream
            .fromZIO(ifOver(angband, token, owner, name, OutputEnd(Some("Its output isn't there any more."))))
            .flatMap(_.fold(ZStream.fail(refused))(ZStream.succeed(_)))
      }
    val whole = ZStream
      .fromZIO(
        ifOver(angband, token, owner, name, OutputEnd())
          .repeat(Schedule.recurUntil[Option[ServerSentEvent]](_.isDefined) <* stateLag)
      )
      .collectSome
    (written ++ whole).takeUntil(_.eventType.contains(RunEndpoint.endEvent))

  private def ifOver(
    angband: AngbandClient,
    token: String,
    owner: ApiOwner,
    name: String,
    end: OutputEnd
  ): IO[ApiFailure, Option[ServerSentEvent]] =
    angband
      .run(token, owner, name)
      .map(_.transformInto[Run].over)
      .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.succeed(true) }
      .map(Option.when(_)(event(RunEndpoint.endEvent, end.toJson)))

  private def event(kind: String, json: String) = ServerSentEvent(data = Some(json), eventType = Some(kind))

  def makeZIO: URIO[SessionService & AngbandClient, RunController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield RunController(sessions, angband)
