package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.Standing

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
        div(cls := "scene-status", "Server status ", ServerStatus())
      ),
      child <-- Session.account.map {
        case Some(account) if account.standing == Standing.User =>
          div(
            cls := "home-actions",
            a(
              cls  := "home-image-button",
              href := s"/${Pages.agents}",
              img(src := "/img/ai/agents.webp", alt := "Agents")
            ),
            a(
              cls  := "home-image-button",
              href := s"/${Pages.runs}",
              img(src := "/img/ai/runs.webp", alt := "Runs")
            )
          )
        case Some(_) =>
          div(
            cls := "home-actions",
            a(cls := "scene-button", href := "/register", "Your request")
          )
        case None => loggedOut
      }
    )

  private def loggedOut =
    val error = Var(auth.LogIn.failure)
    div(
      cls := "home-actions",
      ActionButton.errorText(error.signal),
      ActionButton(Session.logIn(), error.writer)(
        cls := "home-frame-button",
        img(src := "/img/login.webp", alt := "Log in with GitHub"),
        auth.GithubButton.mark
      ),
      "Or",
      a(
        cls  := "home-frame-button",
        href := s"/${Pages.register}",
        img(src := "/img/ask-to-join.webp", alt := "Ask to join")
      )
    )
