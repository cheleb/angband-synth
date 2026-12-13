package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*

/**
 * The scene (`/img/angband.webp`) has a painted title. See the "Scene pages"
 * section of `style.css` for the geometry.
 */
object HomePage:

  def apply(): HtmlElement =
    div(
      cls := "scene-page home-page",
      div(
        cls := "scene",
        h1(cls  := "sr-only", "Angband Synth"),
        img(cls := "home-eye", src := "/img/ai/eye-network.webp", alt := ""),
        child <-- Session.account.map {
          case Some(_) => div(cls := "home-actions", a(cls := "scene-button", href := "/profile", "Profile"))
          case None    => loggedOut
        },
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )

  private def loggedOut =
    div(
      cls := "home-actions",
      a(cls := "scene-button", href           := "/login", "Log in"),
      a(cls := "scene-button secondary", href := "/register", "Ask to join")
    )
