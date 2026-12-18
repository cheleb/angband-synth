package dev.cheleb.angband.web.session

import sttp.model.sse.ServerSentEvent
import sttp.tapir.ztapir.ZioServerSentEvents
import zio.*
import zio.stream.{Stream, ZStream}

/**
 * A page's live stream: server-sent events, for as long as the session.
 */
object LiveEvents:

  val sessionCheck: Duration = 5.seconds

  /**
   * Below the usual timeouts of proxies. It is also how we notice that the
   * browser is gone, when there is nothing else to send.
   */
  val pings: Duration = 20.seconds

  /**
   * The answer has started: the browser can't be told why one failed, and opens
   * it again.
   */
  def serve(
    what: String,
    sessions: SessionService,
    sessionKey: Option[String],
    events: Stream[Throwable, ServerSentEvent]
  ): Stream[Throwable, Byte] =
    ZioServerSentEvents.serialiseSSEToBytes(
      events
        .catchAll(failure => ZStream.fromZIO(ZIO.logWarning(s"following $what: ${failure.getMessage}")).drain)
        .merge(ping.repeat(Schedule.spaced(pings)), ZStream.HaltStrategy.Left)
        .interruptWhen(isOver(sessions, sessionKey))
    )

  /**
   * Signing out, or the token's end, ends the streams opened before it too.
   */
  private[web] def isOver(sessions: SessionService, sessionKey: Option[String]): UIO[Unit] =
    ZIO
      .foreach(sessionKey)(sessions.find)
      .map(_.flatten.isEmpty)
      .orElseSucceed(true)
      .repeat(Schedule.recurUntil[Boolean](identity) && Schedule.spaced(sessionCheck))
      .unit

  /**
   * An event without data: the browser ignores it.
   */
  private val ping: Stream[Nothing, ServerSentEvent] = ZStream.succeed(ServerSentEvent(eventType = Some("ping")))
