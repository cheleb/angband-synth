package com.example.maironconsole.app

import com.raquo.laminar.api.L.*

/**
 * The scene (`/img/angband.webp`) has a painted title. See the "Scene pages"
 * section of `style.css` for the geometry.
 */
object HomePage:

  def apply(): HtmlElement =
    div(
      div(
        cls := "scene-page home-page",
        div(
          cls := "scene",
          h1(cls  := "sr-only", "Angband Synth"),
          img(cls := "home-eye", src := "/img/ai/eye-network.webp", alt := ""),
          child <-- session(loggedOut)(_ =>
            div(cls := "home-actions", a(cls := "scene-button", href := "/profile", "Profile"))
          ),
          div(cls := "scene-status", "Server status ", ServerStatus())
        )
      ),
      div(
        cls := "home-more wa-dark",
        p("Scala 3 full-stack: ZIO + Tapir on the server, Scala.js + Laminar in the browser."),
        FormDemo(),
        three.SpinningCube()
      )
    )

  private def loggedOut =
    div(
      cls := "home-actions",
      a(cls := "scene-button", href           := "/login", "Log in"),
      a(cls := "scene-button secondary", href := "/signup", "Create account")
    )
