package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.registration.*
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.organizationrequest.{AskFailure, OrganizationRequestService}
import zio.*

/**
 * Logging in with GitHub, through angband-api, and who each session is
 * (plans/phase-8-api-and-web.md, decisions 27 to 29).
 */
trait SessionService:
  def start(request: LoginRequest): Task[Started]

  /**
   * GitHub sent the browser back, with `answer`. `loginKey` is the browser's
   * own: without it, or with another login's state, the answer is for someone
   * else.
   */
  def finish(loginKey: Option[String], answer: GitHubAnswer): UIO[LoginEnd]

  def find(sessionKey: String): Task[Option[Session]]

  /**
   * As they are now, for angband-api and the registrations. None when the
   * session is over.
   */
  def account(sessionKey: String): Task[Option[Account]]

  def logout(sessionKey: String): Task[Unit]

final case class Started(loginKey: String, url: String)

final case class GitHubAnswer(code: Option[String], state: Option[String], error: Option[String])

enum LoginEnd:
  case LoggedIn(sessionKey: String, session: Session, lasts: Duration)
  case Failed(why: LoginFailure)

  /**
   * It wasn't a login, but a user asking for an organization: made, unless
   * there's a reason.
   */
  case Asked(failure: Option[AskFailure])

final class SessionServiceLive private (
  angband: AngbandClient,
  registrations: RegistrationPort,
  sessions: SessionStore[Session],
  logins: SessionStore[LoginInProgress],
  requests: OrganizationRequestService
) extends SessionService:

  import SessionServiceLive.*

  override def start(request: LoginRequest): Task[Started] =
    for
      joining  <- ZIO.foreach(request.joining)(join => Messages.tidy(join.message).map(Joining(_)))
      key      <- Secrets.make
      state    <- Secrets.make
      verifier <- Secrets.make
      login    <- angband.startWebLogin(WebLoginRequest(state, Secrets.challenge(verifier))).mapError(Failures.toBrowser)
      _        <- logins.put(key, LoginInProgress(state, verifier, joining), loginLasts)
    yield Started(key, login.authorizationUrl)

  override def finish(loginKey: Option[String], answer: GitHubAnswer): UIO[LoginEnd] =
    ZIO
      .foreach(loginKey)(logins.take)
      .map(_.flatten.filter(login => answer.state.exists(Secrets.same(_, login.state))))
      .flatMap {
        case None                                                => ZIO.succeed(LoginEnd.Failed(LoginFailure.Expired))
        case Some(LoginInProgress(_, verifier, _, Some(asking))) =>
          requests.finish(asking, verifier, answer).map(LoginEnd.Asked(_))
        case Some(login) =>
          (answer.error, answer.code) match
            case (Some("access_denied"), _) => ZIO.succeed(LoginEnd.Failed(LoginFailure.Refused))
            case (None, Some(code))         => exchange(login, code)
            case (error, _)                 =>
              ZIO.logWarning(s"login: GitHub answered ${error.getOrElse("no code")}") *>
                ZIO.succeed(LoginEnd.Failed(LoginFailure.Unavailable))
      }
      .catchAllCause(cause => ZIO.logErrorCause("login", cause).as(LoginEnd.Failed(LoginFailure.Unavailable)))

  private def exchange(login: LoginInProgress, code: String): Task[LoginEnd] =
    angband.finishWebLogin(WebTokenRequest(code, login.codeVerifier)).either.flatMap {
      case Right(token) =>
        for
          now    <- Clock.currentDateTime
          session = Session.OfUser(token.user.id, token.user.github, ApiToken(token.token))
          end    <- open(session, Duration.fromInterval(now, token.expiresAt))
        yield end
      case Left(ApiFailure.Refused(Problem(_, _, "not_a_user", _, Some(account)))) => stranger(login, account)
      case Left(ApiFailure.Refused(problem)) if failures.contains(problem.code)    =>
        ZIO.succeed(LoginEnd.Failed(failures(problem.code)))
      case Left(failure) => ZIO.fail(failure)
    }

  private def stranger(login: LoginInProgress, account: GitHubAccount): Task[LoginEnd] =
    for
      _   <- registrations.notAUser(account.githubId, account.github)
      now <- Clock.currentDateTime
      _   <- ZIO.foreachDiscard(login.joining)(joining =>
             registrations.ask(
               Registration(account.githubId, account.github, joining.message, RegistrationState.Waiting, now)
             )
           )
      end <- open(Session.OfStranger(account.githubId, account.github), strangerLasts)
    yield end

  private def open(session: Session, lasts: Duration): Task[LoginEnd] =
    for
      key <- Secrets.make
      _   <- sessions.put(key, session, lasts)
    yield LoginEnd.LoggedIn(key, session, lasts)

  override def find(sessionKey: String): Task[Option[Session]] = sessions.get(sessionKey)

  override def logout(sessionKey: String): Task[Unit] = sessions.take(sessionKey).unit

  override def account(sessionKey: String): Task[Option[Account]] =
    find(sessionKey).flatMap {
      case None                          => ZIO.none
      case Some(user: Session.OfUser)    => ofUser(sessionKey, user)
      case Some(who: Session.OfStranger) => registrations.find(who.githubId).map(r => Some(Accounts.ofStranger(who, r)))
    }

  private def ofUser(sessionKey: String, user: Session.OfUser): Task[Option[Account]] =
    angband.me(user.token.value).either.flatMap {
      case Right(me) if me.state == UserState.active =>
        Admins
          .users(angband, user)
          .zipWithPar(toFinish(user))((all, owners) =>
            Some(Account(me.github, Standing.User, all.isDefined, onboarding = owners))
          )
      case Right(me) if me.state == UserState.pending => ZIO.some(Account(me.github, Standing.Waiting))
      case Right(me)                                  => ZIO.some(Account(me.github, Standing.Suspended))
      case Left(ApiFailure.Refused(problem))          =>
        problem.code match
          case "user_suspended"                 => ZIO.some(Account(user.github, Standing.Suspended))
          case "unauthenticated" | "not_a_user" => logout(sessionKey).as(None)
          case _                                => ZIO.fail(Failures.toBrowser(ApiFailure.Refused(problem)))
      case Left(failure) => ZIO.fail(Failures.toBrowser(failure))
    }

  /**
   * The organizations they were accepted to onboard, and haven't finished. Only
   * a reminder: without it, they are signed in all the same.
   */
  private def toFinish(user: Session.OfUser): UIO[List[String]] =
    angband
      .onboardings(user.token.value)
      .map(_.filter(o => o.state == "approved" || o.state == "installing").map(_.owner))
      .catchAll(failure => ZIO.logWarning(s"what is there to onboard? ${failure.getMessage}").as(Nil))

object SessionServiceLive:
  /**
   * GitHub's codes last ten minutes.
   */
  val loginLasts: Duration = 10.minutes

  /**
   * A user's session lasts as long as their token.
   */
  val strangerLasts: Duration = 12.hours

  private val failures = Map(
    "login_expired"  -> LoginFailure.Expired,
    "login_refused"  -> LoginFailure.Refused,
    "user_suspended" -> LoginFailure.Suspended
  )

  val layer: URLayer[
    AngbandClient & RegistrationPort & SessionStore[Session] & SessionStore[LoginInProgress] &
      OrganizationRequestService,
    SessionService
  ] = ZLayer.derive[SessionServiceLive]
