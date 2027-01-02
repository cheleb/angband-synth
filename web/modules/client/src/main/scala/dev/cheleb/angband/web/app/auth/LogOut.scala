package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, Session}
import frontroute.BrowserNavigation
import zio.*

/**
 * At the top right of every page, for whoever is logged in, a user or not.
 * Leads to the home page, where one logs in.
 */
object LogOut:

  def apply(): Modifier[HtmlElement] =
    child.maybe <-- Session.account.map(_.isDefined).distinct.map(Option.when(_)(button))

  private def button: HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "log-out",
      child.maybe <-- error.signal.map(_.map(message => span(cls := "scene-error", role := "alert", message))),
      ActionButton(Session.logOut *> ZIO.succeed(BrowserNavigation.pushState(url = "/")), error.writer)(
        img(src := "/img/logout.webp", alt := "Log out")
      ),
      span(cls := "log-out-label", aria.hidden := true, "Logout") // on rollover; the image has its name already
    )
