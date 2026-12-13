package dev.cheleb.angband.web.fake

import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.session.Secrets
import sttp.model.{HeaderNames, StatusCode}
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import sttp.tapir.server.ziohttp.ZioHttpInterpreter
import zio.*
import zio.http.{Response, Routes, Server}

import java.nio.charset.StandardCharsets.UTF_8
import java.util.UUID

/**
 * A stand-in for angband-api and for GitHub's page, for the tests and for
 * working on the pages. It serves `AngbandApi`'s own endpoints, so it answers
 * what the contract says. Nothing here is secret, or real.
 */
final class FakeAngbandApi private (self: UIO[String], callback: String, state: Ref.Synchronized[FakeAngbandApi.State]):

  import FakeAngbandApi.*

  /**
   * What GitHub's page does when `who` says yes: where it sends the browser.
   */
  def approve(who: Account, loginState: String, challenge: String): UIO[String] =
    for
      code <- Secrets.make
      _    <- state.update(s => s.copy(codes = s.codes.updated(code, (who, challenge))))
    yield s"$callback?code=$code&state=$loginState"

  def setState(id: UUID, to: String): UIO[Unit] =
    state.update(s => s.copy(users = s.users.map(u => if u.id == id then u.copy(state = to) else u)))

  def remove(githubId: Long): UIO[Unit] = state.update(s => s.copy(users = s.users.filterNot(_.githubId == githubId)))
  def add(who: Account): UIO[Unit]      = state.update(s => s.copy(users = s.users :+ userOf(who, UserState.active)))
  def users: UIO[List[User]]            = state.get.map(_.users)
  def down(is: Boolean): UIO[Unit]      = state.update(_.copy(down = is))

  private val startWebLogin = AngbandApi.startWebLogin.serverLogic[Task](request =>
    self.flatMap(url =>
      answer(_ =>
        Right(WebLogin(s"$url/login/oauth/authorize?state=${request.state}&code_challenge=${request.codeChallenge}"))
      )
    )
  )

  private val finishWebLogin = AngbandApi.finishWebLogin.serverLogic[Task](request =>
    state
      .modify { s =>
        val used   = s.copy(codes = s.codes - request.code)
        val result = s.codes.get(request.code) match
          case Some((who, challenge)) if Secrets.challenge(request.codeVerifier) == challenge =>
            s.users.find(_.githubId == who.githubId) match
              case None =>
                Left(
                  problem(403, "not_a_user", "not a user").copy(account = Some(GitHubAccount(who.github, who.githubId)))
                )
              case Some(user) if user.state == UserState.suspended =>
                Left(problem(403, "user_suspended", "an admin has suspended you"))
              case Some(user) => Right(user)
          case _ => Left(problem(400, "login_expired", "this login is over, or was used already: start again"))
        (result, used)
      }
      .flatMap {
        case Left(refused) => ZIO.succeed(Left(refused))
        case Right(user)   =>
          for
            now   <- Clock.currentDateTime
            token <- Secrets.make
            _     <- state.update(s => s.copy(tokens = s.tokens.updated(token, user.id)))
          yield Right(Token(token, now.plusHours(12), meOf(user)))
      }
  )

  private val me = AngbandApi.me
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user => _ => ZIO.succeed(meOf(user)))

  private val listUsers = AngbandApi.users
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => UserList(s.users)))

  private val addUser = AngbandApi.addUser
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ =>
      addition =>
        state.modify { s =>
          accounts.find(_.github == addition.github) match
            case None                                                 => (Left(problem(404, "not_found", s"GitHub has no ${addition.github}")), s)
            case Some(a) if addition.githubId.exists(_ != a.githubId) =>
              (Left(problem(409, "conflict", s"${addition.github} is someone else's now")), s)
            case Some(a) =>
              s.users.find(_.githubId == a.githubId) match
                case Some(user) if user.state == UserState.active => (Right(user), s)
                case Some(user)                                   => (Left(problem(409, "conflict", s"${a.github} is ${user.state}")), s)
                case None                                         =>
                  val user = User(idOf(a.githubId), a.github, a.githubId, UserState.active)
                  (Right(user), s.copy(users = s.users :+ user))
        }
    )

  private def answer[A](f: State => Either[Problem, A]): UIO[Either[Problem, A]] =
    state.get.map(s => if s.down then Left(problem(503, "unavailable", "try again")) else f(s))

  /**
   * GitHub's page: choose who you are.
   */
  private val page = endpoint.get
    .in("login" / "oauth" / "authorize")
    .in(query[String]("state"))
    .in(query[String]("code_challenge"))
    .out(htmlBodyUtf8)
    .serverLogicSuccess[Task]((loginState, challenge) =>
      ZIO.succeed(
        accounts
          .map(a =>
            s"""<p><a href="/as/${a.github}?state=$loginState&code_challenge=$challenge">${a.github}: ${a.what}</a>"""
          )
          .mkString(
            "<!DOCTYPE html><title>Not GitHub</title><h1>Not GitHub: who are you?</h1>",
            "\n",
            s"""<p><a href="$callback?error=access_denied&state=$loginState">Refuse</a>"""
          )
      )
    )

  private val choose = endpoint.get
    .in("as" / path[String]("who"))
    .in(query[String]("state"))
    .in(query[String]("code_challenge"))
    .out(statusCode(StatusCode.Found))
    .out(header[String](HeaderNames.Location))
    .errorOut(stringBody)
    .serverLogic[Task]((who, loginState, challenge) =>
      accounts.find(_.github == who) match
        case None    => ZIO.succeed(Left("who?"))
        case Some(a) => approve(a, loginState, challenge).map(Right(_))
    )

  private def routes: Routes[Any, Response] =
    ZioHttpInterpreter().toHttp(
      List[ServerEndpoint[Any, Task]](startWebLogin, finishWebLogin, me, listUsers, addUser)
        .map(_.prependSecurityIn("v1")) ++ List[ServerEndpoint[Any, Task]](page, choose)
    )

object FakeAngbandApi:

  final case class Account(github: String, githubId: Long, what: String)

  val alice = Account("alice", 90001, "an admin")
  val bob   = Account("bob", 90002, "a user")
  val carol = Account("carol", 90003, "suspended")
  val dan   = Account("dan", 90004, "nobody yet")
  val erin  = Account("erin", 90005, "nobody yet")

  private val accounts = List(alice, bob, carol, dan, erin)

  def idOf(githubId: Long): UUID = UUID.nameUUIDFromBytes(githubId.toString.getBytes(UTF_8))

  final case class State(
    users: List[User],
    tokens: Map[String, UUID] = Map.empty,
    codes: Map[String, (Account, String)] = Map.empty,
    down: Boolean = false
  ):
    def who(token: String): Either[Problem, User] =
      tokens.get(token) match
        case None     => Left(problem(401, "unauthenticated", "log in"))
        case Some(id) =>
          users.find(_.id == id) match
            case None                                            => Left(problem(403, "not_a_user", "you aren't a user any more"))
            case Some(user) if user.state == UserState.suspended =>
              Left(problem(403, "user_suspended", "an admin has suspended you"))
            case Some(user) => Right(user)

    def admin(token: String): Either[Problem, User] =
      who(token).filterOrElse(_.github == alice.github, problem(403, "forbidden", "that's an admin's"))

  private def problem(status: Int, code: String, detail: String) = Problem(code, status, code, Some(detail))

  private def meOf(user: User) = Me(user.id, user.github, user.state)

  private def userOf(a: Account, state: String) = User(idOf(a.githubId), a.github, a.githubId, state)

  private def make(self: UIO[String], callback: String): UIO[FakeAngbandApi] =
    Ref.Synchronized
      .make(
        State(
          List(userOf(alice, UserState.active), userOf(bob, UserState.active), userOf(carol, UserState.suspended))
        )
      )
      .map(FakeAngbandApi(self, callback, _))

  private def address(port: Int) = s"http://127.0.0.1:$port"

  /**
   * On a port of its own, with the client's configuration for it.
   */
  def layer(callback: String): TaskLayer[FakeAngbandApi & AngbandClientConfig] =
    Server.defaultWith(_.binding("127.0.0.1", 0)) >>> ZLayer.fromZIOEnvironment {
      for
        server <- ZIO.service[Server]
        fake   <- make(server.port.map(address), callback)
        _      <- server.install(fake.routes)
        port   <- server.port // once it listens, which installing the routes starts
      yield ZEnvironment(fake, AngbandClientConfig(sttp.model.Uri.unsafeParse(address(port)), "test"))
    }

  /**
   * For the development server: `scripts/fake-api.sh`.
   */
  def serve(port: Int, callback: String): Task[Nothing] =
    for
      fake <- make(ZIO.succeed(s"http://localhost:$port"), callback)
      _    <- Console.printLine(s"Not angband-api, not GitHub: http://localhost:$port, back to $callback")
      end  <- Server.serve(fake.routes).provide(Server.defaultWith(_.binding("127.0.0.1", port)))
    yield end

object FakeAngbandApiMain extends ZIOAppDefault:
  def run =
    FakeAngbandApi.serve(8081, sys.env.getOrElse("ANGBAND_WEB_CALLBACK", "http://localhost:5173/login/callback"))
