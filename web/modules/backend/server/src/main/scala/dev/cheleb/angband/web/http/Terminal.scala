package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{LiveEvents, SessionService}
import zio.*
import zio.http.*
import zio.http.ChannelEvent.Read

import java.nio.charset.StandardCharsets.UTF_8

/**
 * A command in an agent, or its harness, in the browser (plan, step 10c): the
 * page speaks `angband.exec.v1` (api/exec.md) to us, and we open it on
 * angband-api with the user's token, then pass the frames on, both ways.
 *
 * Its own page, `/terminal/<agent>`, gets a policy of its own: xterm.js writes
 * `<style>` elements.
 */
object Terminal:

  /**
   * As angband-api's: below the usual timeouts of proxies.
   */
  val pings: Duration = 30.seconds

  /**
   * A frame the page may send: zio-http refuses one of more. The page cuts what
   * it sends below it.
   */
  val maxFrame: Int = 65536

  /**
   * The page's policy: the others', but for styles written by the page.
   */
  val policy: String =
    "default-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; " +
      "form-action 'none'; frame-ancestors 'none'"

  def routes(origin: String, sessions: SessionService, angband: AngbandClient): Routes[Any, Response] =
    Routes(
      Method.GET / "api" / "agents" / string("name") / "terminal" ->
        handler((name: String, request: Request) => open(origin, sessions, angband, name, request)),
      Method.GET / Pages.terminal / string("name") -> handler((_: String, _: Request) => page)
    )

  /**
   * A WebSocket opens with a `GET`, which `Guard.sameOrigin` lets through:
   * another site's page could otherwise open a terminal with the user's cookie.
   */
  private def open(
    origin: String,
    sessions: SessionService,
    angband: AngbandClient,
    name: String,
    request: Request
  ): ZIO[Any, Response, Response] =
    for
      _ <- ZIO
             .fail(refused(Status.Forbidden, "This terminal isn't opened from Angband's pages"))
             .unless(request.rawHeader("origin").contains(origin))
      key      = request.cookie(Cookies.session).map(_.content)
      session <-
        ZIO.foreach(key)(sessions.find).map(_.flatten).orElseFail(refused(Status.ServiceUnavailable, "Try again"))
      user <- session match
                case Some(user: Session.OfUser) => ZIO.succeed(user)
                case Some(_)                    => ZIO.fail(refused(Status.Forbidden, "You aren't a user"))
                case None                       => ZIO.fail(refused(Status.Unauthorized, "You aren't signed in"))
      _ <- ZIO
             .fail(refused(Status.BadRequest, s"A terminal is a WebSocket speaking ${Exec.protocol}"))
             .unless(isUpgrade(request) && offered(request))
      wanted <- ZIO.fromEither(execRequest(request)).mapError(refused(Status.BadRequest, _))
      _      <- ZIO.logInfo(s"terminal $name: ${said(wanted.what)}, opened by ${user.id}")
      answer <- Handler
                  .webSocket(relay(_, angband, sessions, key, user, name, wanted))
                  // Its close frames come to us: zio-http's answer to one would be a second, after ours.
                  .withConfig(WebSocketConfig.default.subProtocol(Some(Exec.protocol)).forwardCloseFrames(true))
                  .toResponse
    yield answer

  private def relay(
    ch: WebSocketChannel,
    angband: AngbandClient,
    sessions: SessionService,
    key: Option[String],
    user: Session.OfUser,
    name: String,
    wanted: ExecRequest
  ): Task[Unit] =
    val token = user.token.value
    // One close frame, whoever closes first: ours, or our answer to the page's.
    Ref.make(false).flatMap { closed =>
      def close(status: Int, reason: Option[String]): UIO[Unit] =
        closed
          .getAndSet(true)
          .flatMap(done => ch.send(Read(WebSocketFrame.Close(status, reason))).ignore.unless(done).unit)
      ZIO
        .scoped(
          // The agent first: the opening of a WebSocket that is refused loses the problem.
          angband
            .agent(token, name)
            .filterOrFail(agent => wanted.what != ExecWhat.Harness || agent.harness.isDefined)(unrecorded)
            .zipRight(angband.exec(token, name, wanted))
            .either
            .flatMap {
              case Left(failure) =>
                ZIO.logInfo(s"terminal $name: refused, ${failure.getMessage}") *>
                  send(ch, Exec.exitWith(problemOf(failure))) *> close(1000, None)
              case Right(session) =>
                val fromAgent = session.events.runForeach {
                  case ExecEvent.Frame(bytes)           => send(ch, bytes)
                  case ExecEvent.Closed(1000, _)        => close(1000, None)
                  case ExecEvent.Closed(status, reason) =>
                    ZIO.logWarning(s"terminal $name: angband-api closed with $status $reason") *>
                      close(1011, Some("angband-api ended the session"))
                  case ExecEvent.Broken(reason) =>
                    ZIO.logWarning(s"terminal $name: ${reason.getMessage}") *>
                      close(1011, Some("The connection to angband-api broke"))
                }
                val fromPage = ch.receiveAll {
                  case Read(WebSocketFrame.Binary(bytes)) if bytes.nonEmpty && Exec.fromClient(bytes(0)) =>
                    session.send(bytes)
                  case Read(WebSocketFrame.Binary(_) | WebSocketFrame.Text(_)) =>
                    close(1002, Some(s"That isn't ${Exec.protocol}"))
                  case Read(WebSocketFrame.Close(_, _)) => close(1000, None) *> ch.shutdown
                  case _                                => ZIO.unit
                }
                val signedOut = LiveEvents.isOver(sessions, key) *> close(1008, Some("Signed out"))
                val pinging   = (ZIO.sleep(pings) *> ch.send(Read(WebSocketFrame.Ping))).forever
                fromAgent.raceFirst(fromPage).raceFirst(signedOut).raceFirst(pinging)
            }
        )
        .ensuring(ZIO.logInfo(s"terminal $name: closed") *> ch.shutdown)
    }

  private def send(ch: WebSocketChannel, bytes: Chunk[Byte]): Task[Unit] =
    ch.send(Read(WebSocketFrame.Binary(bytes)))

  /**
   * angband-api refuses it too, but its reason would be lost.
   */
  private val unrecorded: ApiFailure = ApiFailure.Refused(
    Problem(
      "This agent started before Angband recorded harnesses: start it again, or open a shell",
      409,
      "conflict"
    )
  )

  private def said(what: ExecWhat): String =
    what match
      case ExecWhat.Harness        => "its harness"
      case ExecWhat.Command(words) => words.head

  private def problemOf(failure: ApiFailure): Problem =
    failure match
      case ApiFailure.Refused(problem) => problem
      case ApiFailure.NoAnswer(_)      => Problem("angband-api didn't answer", 503, "unavailable")

  private def isUpgrade(request: Request): Boolean =
    request.rawHeader("upgrade").exists(_.equalsIgnoreCase("websocket"))

  private def offered(request: Request): Boolean =
    request.rawHeader("sec-websocket-protocol").exists(_.split(',').map(_.trim).contains(Exec.protocol))

  /**
   * Always a terminal, with input: that's what the page is.
   */
  private def execRequest(request: Request): Either[String, ExecRequest] =
    val query                                          = request.queryParameters
    val command                                        = query.getAll("command").toList
    val harness                                        = query.getAll("harness").headOption.contains("true")
    def size(key: String): Either[String, Option[Int]] =
      query.getAll(key).headOption match
        case None        => Right(None)
        case Some(value) =>
          value.toIntOption.filter(n => n >= 1 && n <= 10000).map(Some(_)).toRight(s"$key: a number from 1 to 10000")
    for
      what <-
        if harness then Either.cond(command.isEmpty, ExecWhat.Harness, "harness or command, not both")
        else
          Either.cond(
            command.nonEmpty && command.forall(_.nonEmpty),
            ExecWhat.Command(command),
            "command: the command to run, or harness=true"
          )
      cols <- size("cols")
      rows <- size("rows")
    yield ExecRequest(what, tty = true, stdin = true, cols, rows)

  private def refused(status: Status, why: String): Response = Response.text(why).status(status)

  private val page: ZIO[Any, Response, Response] =
    ZIO
      .attemptBlockingIO(
        Option(getClass.getClassLoader.getResourceAsStream("public/terminal.html")).map(in =>
          try String(in.readAllBytes, UTF_8)
          finally in.close()
        )
      )
      .orElseFail(Response.internalServerError)
      .flatMap {
        case None       => ZIO.fail(Response.notFound)
        case Some(html) =>
          ZIO.succeed(
            Response(
              Status.Ok,
              Headers(
                Header.ContentType(MediaType.text.html, charset = Some(UTF_8)),
                Header.Custom("Content-Security-Policy", policy),
                Header.Custom("Cache-Control", "no-store")
              ),
              Body.fromString(html)
            )
          )
      }
