package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.app.{ActionButton, ServerStatus, Session}
import dev.cheleb.ziotapir.laminar.*
import frontroute.BrowserNavigation
import org.scalajs.dom
import zio.*

/**
 * The scene (`/img/angband-login-closed.webp`) has a login form painted in it,
 * with a password: `.login-panel` covers it, since people only log in with
 * GitHub. See the "Scene pages" section of `style.css` for the geometry.
 *
 * GitHub sends a user back here: the gate opens for whoever is signed in.
 */
object LoginPage:

  def apply(): HtmlElement =
    val gate  = CastleGate()
    val error = Var(failure)
    div(
      cls := "scene-page login-page",
      cls("opening") <-- gate.opening,
      Session.account.map(_.exists(_.standing == Standing.User)).distinct --> { isUser =>
        if isUser then (gate.open *> ZIO.succeed(enter())).run
      },
      div(
        cls := "scene",
        h1(cls := "sr-only", "Angband Synth"),
        gate.element,
        div(
          cls := "login-panel",
          p("Angband knows you by your GitHub account."),
          GithubButton("Log in with GitHub", error.writer),
          ActionButton.errorText(error.signal),
          p("It asks GitHub who you are, and for nothing else."),
          a(href := s"/${Pages.register}", "New to the Wastes? Ask to join")
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )

  /**
   * Unless they left the page while the gate was opening.
   */
  private def enter(): Unit =
    if dom.window.location.pathname == s"/${Pages.login}" then
      BrowserNavigation.replaceState(url = s"/${Pages.profile}")

  /**
   * Why GitHub sent them back here without a session.
   */
  private def failure: Option[String] =
    Option(dom.URLSearchParams(dom.window.location.search).get(LoginFailure.parameter)).map { name =>
      LoginFailure.values.find(_.name == name) match
        case Some(LoginFailure.Expired)   => "That login took too long, or was used already: start again."
        case Some(LoginFailure.Refused)   => "You said no on GitHub's page."
        case Some(LoginFailure.Suspended) => "An admin has suspended your account."
        case _                            => "Logging in didn't work: try again, or tell an admin."
    }
