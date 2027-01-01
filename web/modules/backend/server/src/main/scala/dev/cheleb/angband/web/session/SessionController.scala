package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.SessionEndpoint
import dev.cheleb.angband.web.organizationrequest.AskFailure
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.model.headers.CookieValueWithMeta
import sttp.model.{HeaderNames, StatusCode}
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import zio.*

class SessionController private (sessions: SessionService) extends BaseController[ZioStreams]:

  private val whoAmI: ServerEndpoint[Any, Task] = SessionEndpoint.whoAmI
    .in(cookie[Option[String]](Cookies.session))
    .serverLogicRecoverErrors[Task](key =>
      ZIO.foreach(key)(sessions.account).map(account => WhoAmI(account.flatten)).logged("who is it")
    )

  private val login: ServerEndpoint[Any, Task] = SessionEndpoint.login
    .out(setCookie(Cookies.login))
    .serverLogicRecoverErrors[Task](request =>
      sessions
        .start(request)
        .map(started => (LoginStarted(started.url), Cookies.ofLogin(started.loginKey, SessionServiceLive.loginLasts)))
        .logged("starting a login")
    )

  private val logout: ServerEndpoint[Any, Task] = SessionEndpoint.logout
    .in(cookie[Option[String]](Cookies.session))
    .out(setCookie(Cookies.session))
    .serverLogicRecoverErrors[Task](key =>
      ZIO.foreachDiscard(key)(sessions.logout).as(Cookies.noSession).logged("logging out")
    )

  /**
   * Where GitHub sends the browser back (`api.webLogin.callbackUrl` of the
   * chart). Not in `shared`: no script calls it.
   */
  private val callback: ServerEndpoint[Any, Task] = endpoint.get
    .in("login" / "callback")
    .in(query[Option[String]]("code"))
    .in(query[Option[String]]("state"))
    .in(query[Option[String]]("error"))
    .in(cookie[Option[String]](Cookies.login))
    .out(statusCode(StatusCode.Found))
    .out(header[String](HeaderNames.Location))
    .out(setCookie(Cookies.login))
    .out(setCookieOpt(Cookies.session))
    .serverLogicSuccess[Task]((code, state, error, key) =>
      sessions.finish(key, GitHubAnswer(code, state, error)).map { login =>
        val (page, session) = SessionController.after(login)
        (page, Cookies.noLogin, session)
      }
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(whoAmI, login, logout, callback)

object SessionController:

  def makeZIO: URIO[SessionService, SessionController] = ZIO.serviceWith[SessionService](SessionController(_))

  private def after(login: LoginEnd): (String, Option[CookieValueWithMeta]) =
    login match
      case LoginEnd.LoggedIn(key, session, lasts) => (s"/${home(session)}", Some(Cookies.ofSession(key, lasts)))
      case LoginEnd.Failed(why)                   => (s"/?${LoginFailure.parameter}=${why.name}", None)
      case LoginEnd.Asked(failure)                =>
        (s"/${Pages.onboardings}" + failure.fold("")(why => s"?${AskFailure.parameter}=${why.name}"), None)

  private def home(session: Session): String =
    session match
      case _: Session.OfUser     => ""
      case _: Session.OfStranger => Pages.register
