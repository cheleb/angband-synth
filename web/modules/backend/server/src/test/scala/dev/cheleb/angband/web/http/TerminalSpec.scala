package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.agent.StartServiceLive
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.config.ServerConfig
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.fake.FakeAngbandApi
import dev.cheleb.angband.web.agentprofile.{AgentProfileServiceLive, SavedProfilesInMemory}
import dev.cheleb.angband.web.onboarding.{OnboardingServiceLive, OnboardingsInMemory}
import dev.cheleb.angband.web.organizationrequest.*
import dev.cheleb.angband.web.registration.{RegistrationServiceLive, RegistrationsInMemory}
import dev.cheleb.angband.web.session.{SessionService, SessionServiceLive}
import zio.*
import zio.http.{Response, Routes, Server as ZServer}
import zio.test.*

import java.net.URI
import java.net.http.{HttpClient, WebSocket, WebSocketHandshakeException}
import java.nio.ByteBuffer
import java.nio.charset.StandardCharsets.UTF_8
import java.util.concurrent.{CompletableFuture, CompletionException, CompletionStage}

/**
 * The terminal (step 10c): our routes served on a port, as a browser reaches
 * them, a WebSocket from the page, and the stand-in for angband-api with its
 * pretend shell.
 */
object TerminalSpec extends ZIOSpecDefault:

  /**
   * The page's side: the frames it got, and how it ended.
   */
  enum Got:
    case Frame(bytes: Chunk[Byte])
    case Closed(status: Int, reason: String)

  final class Page(ws: WebSocket, got: Queue[Got]):
    def send(channel: Byte, text: String): Task[Unit] =
      ZIO.fromCompletionStage(ws.sendBinary(ByteBuffer.wrap((channel +: text.getBytes(UTF_8)).toArray), true)).unit

    /**
     * Frames until one is enough, or the end: what was written, the exit frame,
     * and how it closed.
     */
    def until(enough: String => Boolean): Task[(String, Option[String], Option[Got.Closed])] =
      def loop(text: String, exit: Option[String]): Task[(String, Option[String], Option[Got.Closed])] =
        got.take.flatMap {
          case Got.Frame(bytes) if bytes.head == Exec.Channel.exit =>
            loop(text, Some(String(bytes.drop(1).toArray, UTF_8)))
          case Got.Frame(bytes) =>
            val more = text + String(bytes.drop(1).toArray, UTF_8)
            if enough(more) then ZIO.succeed((more, exit, None)) else loop(more, exit)
          case closed: Got.Closed => ZIO.succeed((text, exit, Some(closed)))
        }
      loop("", None).timeoutFail(RuntimeException("nothing in time"))(10.seconds)

    def toEnd: Task[(String, Option[String], Option[Got.Closed])] = until(_ => false)

  /**
   * The page reads a frame every `slow`, or as fast as it can.
   */
  private def listener(got: Queue[Got], runtime: Runtime[Any], slow: Option[Duration]) = new WebSocket.Listener:
    private val parts                  = java.io.ByteArrayOutputStream()
    override def onOpen(ws: WebSocket) = ws.request(1)
    // Before asking for the next frame, or two in a row could swap: an exit frame, then the close (CI did).
    private def offer(g: Got): Unit =
      Unsafe.unsafe(implicit u => runtime.unsafe.run(got.offer(g).unit).getOrThrowFiberFailure())
    override def onBinary(ws: WebSocket, data: ByteBuffer, last: Boolean): CompletionStage[?] =
      val bytes = new Array[Byte](data.remaining)
      data.get(bytes)
      parts.write(bytes)
      if last then
        val whole = Chunk.fromArray(parts.toByteArray)
        parts.reset()
        offer(Got.Frame(whole))
      slow.fold(ws.request(1))(d => CompletableFuture.runAsync { () => Thread.sleep(d.toMillis); ws.request(1) }: Unit)
      null
    override def onClose(ws: WebSocket, status: Int, reason: String): CompletionStage[?] =
      offer(Got.Closed(status, reason))
      null

  /**
   * Opens the page's WebSocket: the page, or the status it was refused with.
   */
  private def open(
    port: Int,
    path: String,
    cookie: Option[String],
    origin: String = Browser.origin,
    protocols: List[String] = List(Exec.protocol),
    slow: Option[Duration] = None
  ): ZIO[Scope, Throwable, Either[Int, Page]] =
    for
      http    <- ZIO.acquireRelease(ZIO.succeed(HttpClient.newHttpClient))(h => ZIO.succeed(h.shutdownNow()))
      got     <- Queue.unbounded[Got]
      runtime <- ZIO.runtime[Any]
      builder  = http.newWebSocketBuilder().header("Origin", origin)
      _        = cookie.foreach(c => builder.header("Cookie", s"${Cookies.session}=$c"))
      _        = protocols match
            case first :: more => builder.subprotocols(first, more*)
            case Nil           => ()
      page <- ZIO
                .fromCompletionStage(
                  builder.buildAsync(URI.create(s"ws://127.0.0.1:$port$path"), listener(got, runtime, slow))
                )
                .map(ws => Right(Page(ws, got)))
                .catchSome {
                  case e: CompletionException if e.getCause.isInstanceOf[WebSocketHandshakeException] =>
                    ZIO.succeed(Left(e.getCause.asInstanceOf[WebSocketHandshakeException].getResponse.statusCode))
                  case e: WebSocketHandshakeException => ZIO.succeed(Left(e.getResponse.statusCode))
                }
    yield page

  private val port    = ZIO.service[Int]
  private val fake    = ZIO.service[FakeAngbandApi]
  private val browser = ZIO.serviceWithZIO[Routes[Any, Response]](Browser.open)

  private def signedIn(who: FakeAngbandApi.Account): RIO[FakeAngbandApi & Routes[Any, Response], (Browser, String)] =
    for
      f   <- fake
      b   <- browser
      _   <- b.logIn(f, who)
      key <- b.cookies.map(_(Cookies.session))
    yield (b, key)

  private def withAgent(who: FakeAngbandApi.Account) =
    fake.flatMap(_.agents(who, FakeAngbandApi.agentOf("orca", "angband/orca")))

  private val shell = "/api/agents/orca/terminal?command=bash&cols=100&rows=30"

  def spec = suite("the terminal")(
    test("Alice types a command, reads its answer and its exit code; the size follows") {
      ZIO.scoped(
        for
          _                 <- withAgent(FakeAngbandApi.alice)
          (_, key)          <- signedIn(FakeAngbandApi.alice)
          p                 <- port
          page              <- open(p, shell, Some(key)).flatMap(ZIO.fromEither(_).mapError(s => RuntimeException(s"refused: $s")))
          _                 <- page.send(Exec.Channel.stdin, "hello\r")
          (said, _, _)      <- page.until(_.contains("you said: hello"))
          _                 <- page.send(Exec.Channel.stdin, "size\r")
          (first, _, _)     <- page.until(_.contains("size "))
          _                 <- page.send(Exec.Channel.resize, """{"cols":120,"rows":40}""")
          _                 <- page.send(Exec.Channel.stdin, "size\r")
          (next, _, _)      <- page.until(_.contains("size "))
          _                 <- page.send(Exec.Channel.stdin, "exit 3\r")
          (_, exit, closed) <- page.toEnd
        yield assertTrue(
          said.contains("hello"),
          first.contains("size 100x30"),
          next.contains("size 120x40"),
          exit.contains("""{"code":3}"""),
          closed.map(_.status).contains(1000)
        )
      )
    },
    test("its harness: the one the agent runs, and a reason when none is recorded") {
      val harness = (agent: String) => s"/api/agents/$agent/terminal?harness=true&cols=100&rows=30"
      ZIO.scoped(
        for
          _ <- fake.flatMap(
                 _.agents(
                   FakeAngbandApi.alice,
                   FakeAngbandApi.agentOf("orca", "angband/orca", harness = Some("other")),
                   FakeAngbandApi.agentOf("old", "angband/orca", harness = None)
                 )
               )
          (_, key) <- signedIn(FakeAngbandApi.alice)
          p        <- port
          page     <- open(p, harness("orca"), Some(key)).flatMap(
                    ZIO.fromEither(_).mapError(s => RuntimeException(s"refused: $s"))
                  )
          (said, _, _) <- page.until(_.contains("this is"))
          old          <- open(p, harness("old"), Some(key)).flatMap(
                   ZIO.fromEither(_).mapError(s => RuntimeException(s"refused: $s"))
                 )
          (_, exit, closed) <- old.toEnd
          both              <- open(p, harness("orca") + "&command=bash", Some(key))
        yield assertTrue(
          said.contains("this is other"),
          exit.exists(e => e.contains("conflict") && e.contains("before Angband recorded harnesses")),
          closed.map(_.status).contains(1000),
          both == Left(400)
        )
      )
    },
    test("another site's page, no session, or no subprotocol: refused before the upgrade") {
      ZIO.scoped(
        for
          _        <- withAgent(FakeAngbandApi.alice)
          (_, key) <- signedIn(FakeAngbandApi.alice)
          p        <- port
          foreign  <- open(p, shell, Some(key), origin = "https://evil.test")
          nobody   <- open(p, shell, None)
          other    <- open(p, shell, Some(key), protocols = List("other"))
          nothing  <- open(p, "/api/agents/orca/terminal", Some(key))
        yield assertTrue(foreign == Left(403), nobody == Left(401), other == Left(400), nothing == Left(400))
      )
    },
    test("Bob, on Alice's agent: the problem, as an exit frame") {
      ZIO.scoped(
        for
          _                 <- withAgent(FakeAngbandApi.alice)
          (_, key)          <- signedIn(FakeAngbandApi.bob)
          p                 <- port
          page              <- open(p, shell, Some(key)).flatMap(ZIO.fromEither(_).mapError(s => RuntimeException(s"refused: $s")))
          (_, exit, closed) <- page.toEnd
        yield assertTrue(exit.exists(_.contains("not_found")), closed.map(_.status).contains(1000))
      )
    },
    test("signed out, it closes") {
      ZIO.scoped(
        for
          _              <- withAgent(FakeAngbandApi.alice)
          (b, key)       <- signedIn(FakeAngbandApi.alice)
          p              <- port
          page           <- open(p, shell, Some(key)).flatMap(ZIO.fromEither(_).mapError(s => RuntimeException(s"refused: $s")))
          _              <- page.send(Exec.Channel.stdin, "still here\r")
          (said, _, _)   <- page.until(_.contains("you said: still here"))
          _              <- b.post("/api/logout")
          (_, _, closed) <- page.toEnd
        yield assertTrue(said.contains("still here"), closed.map(_.status).contains(1008))
      )
    },
    test("a page that reads slowly slows the command down") {
      ZIO.scoped(
        for
          _        <- withAgent(FakeAngbandApi.alice)
          (_, key) <- signedIn(FakeAngbandApi.alice)
          p        <- port
          _        <- open(p, "/api/agents/orca/terminal?command=flood", Some(key), slow = Some(50.millis))
          _        <- ZIO.sleep(3.seconds)
          sent     <- fake.flatMap(_.flooded)
          _        <- ZIO.logInfo(s"flood: $sent frames of 64 KiB sent, in 3 s, to a page reading one every 50 ms")
        // Unchecked, 3 s is thousands of 64 KiB frames; read, about 60, and the buffers on the way.
        yield assertTrue(sent < 400L)
      )
    }
  ).provide(
    FakeAngbandApi.layer(s"${Browser.origin}/login/callback"),
    AngbandClientLive.layer,
    RegistrationsInMemory.layer,
    OnboardingsInMemory.layer,
    SavedProfilesInMemory.layer,
    InMemorySessionStore.layer[Session],
    InMemorySessionStore.layer[LoginInProgress],
    SessionServiceLive.layer,
    RegistrationServiceLive.layer,
    OrganizationRequestsInMemory.layer,
    OrganizationRequestServiceLive.layer,
    OnboardingServiceLive.layer,
    AgentProfileServiceLive.layer,
    StartServiceLive.layer,
    app,
    served
  ) @@ TestAspect.withLiveClock @@ TestAspect.sequential @@ TestAspect.timeout(2.minutes)

  private val config = ServerConfig(8080, docs = false, Browser.origin)

  private val app: RLayer[Deps, Routes[Any, Response]] =
    ZLayer.fromZIO(
      for
        api      <- HttpApi.endpoints
        sessions <- ZIO.service[SessionService]
        angband  <- ZIO.service[AngbandClient]
      yield Server.routes(config, api, terminal = Terminal.routes(config.origin, sessions, angband))
    )

  private val served: RLayer[Routes[Any, Response], Int] =
    ZServer.defaultWith(_.binding("127.0.0.1", 0)) >>> ZLayer.fromZIO(
      for
        routes <- ZIO.service[Routes[Any, Response]]
        server <- ZIO.service[ZServer]
        _      <- server.install(routes)
        port   <- server.port
      yield port
    ) ++ ZLayer.service[Routes[Any, Response]]
