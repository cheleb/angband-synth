package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.http.endpoints.{RegistrationEndpoint, SessionEndpoint}
import dev.cheleb.ziotapir.*
import org.scalajs.dom
import zio.*

/**
 * Who is signed in, for the pages. The session itself is a cookie that scripts
 * can't read: nothing here is a credential, and nothing is kept in the
 * browser's storage.
 */
object Session:

  enum State:
    case Checking
    case Known(account: Option[Account])
    case Unreachable

  private val current = Var[State](State.Checking)

  val state: Signal[State]             = current.signal.distinct
  val account: Signal[Option[Account]] = state.map {
    case State.Known(account) => account
    case _                    => None
  }

  /**
   * The organizations still to onboard, as a page has just read them: the
   * menu's count.
   */
  val onboarding: Observer[List[String]] = Observer(owners =>
    current.update {
      case State.Known(Some(account)) => State.Known(Some(account.copy(onboarding = owners)))
      case other                      => other
    }
  )

  /**
   * Asks the server. What was known stays until it answers.
   */
  val refresh: RIO[BackendClient, Unit] =
    SessionEndpoint
      .whoAmI(())
      .map(answer => State.Known(answer.account))
      .catchAll(_ => ZIO.succeed(State.Unreachable))
      .map(current.set)

  /**
   * Leaves for GitHub's page, which sends the browser back here.
   */
  def logIn(joining: Option[JoinRequest] = None): RIO[BackendClient, Unit] =
    SessionEndpoint.login(LoginRequest(joining)).map(started => dom.window.location.assign(started.url))

  val logOut: RIO[BackendClient, Unit] = SessionEndpoint.logout(()).as(current.set(State.Known(None)))

  def ask(message: Option[String]): RIO[BackendClient, Unit] =
    RegistrationEndpoint.ask(JoinRequest(message)).map(account => current.set(State.Known(Some(account))))
