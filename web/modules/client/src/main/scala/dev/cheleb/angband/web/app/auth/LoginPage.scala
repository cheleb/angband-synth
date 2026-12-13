package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.ServerStatus

/**
 * The scene (`/img/angband-login-closed.webp`) has a login form painted in it,
 * with a password: `.login-panel` covers it, since people only log in with
 * GitHub. See the "Scene pages" section of `style.css` for the geometry.
 */
object LoginPage:

  def apply(): HtmlElement =
    val gate = CastleGate()
    div(
      cls := "scene-page login-page",
      cls("opening") <-- gate.opening,
      div(
        cls := "scene",
        h1(cls := "sr-only", "Angband Synth"),
        gate.element,
        div(
          cls := "login-panel",
          p("Angband knows you by your GitHub account."),
          GithubButton("Log in with GitHub"),
          p("It asks GitHub who you are, and for nothing else."),
          a(href := "/register", "New to the Wastes? Ask to join")
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )
