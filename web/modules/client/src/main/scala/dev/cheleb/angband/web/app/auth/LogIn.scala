package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.account.LoginFailure
import dev.cheleb.angband.web.app.{ActionButton, Session}
import org.scalajs.dom

/**
 * Logging in leaves for GitHub's page at once: there is no login page here.
 */
object LogIn:

  /**
   * Reads as a link, with what went wrong next to it.
   */
  def link(label: String): HtmlElement =
    val error = Var(Option.empty[String])
    span(
      ActionButton(Session.logIn(), error.writer)(cls := "link-button login-link", label),
      child.maybe <-- error.signal.map(_.map(message => span(cls := "scene-error", role := "alert", " ", message)))
    )

  /**
   * Why GitHub sent them back to the home page without a session.
   */
  def failure: Option[String] =
    Option(dom.URLSearchParams(dom.window.location.search).get(LoginFailure.parameter)).map { name =>
      LoginFailure.values.find(_.name == name) match
        case Some(LoginFailure.Expired)   => "That login took too long, or was used already: start again."
        case Some(LoginFailure.Refused)   => "You said no on GitHub's page."
        case Some(LoginFailure.Suspended) => "An admin has suspended your account."
        case _                            => "Logging in didn't work: try again, or tell an admin."
    }
