package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.ServerStatus
import dev.cheleb.angband.web.domain.registration.Registration

/**
 * Asking to join. GitHub says who it is: only a message to the admins is asked
 * for, and it's optional. The panel stands below the painted title of the home
 * page scene (`/img/angband.webp`). See the "Scene pages" section of
 * `style.css`.
 */
object RegisterPage:

  def apply(): HtmlElement =
    val message = Var("")
    div(
      cls := "scene-page register-page",
      div(
        cls := "scene",
        div(
          cls := "register-panel",
          h1("Ask to join"),
          p("An admin lets you in. Until then, you can't start agents."),
          label(
            "A message for the admins (optional)",
            textArea(
              cls         := "scene-field",
              maxLength   := Registration.maxMessageLength,
              placeholder := "Who you are, what you would like to do",
              controlled(value <-- message.signal, onInput.mapToValue --> message.writer)
            )
          ),
          GithubButton("Continue with GitHub"),
          p("A user already? ", a(href := "/login", "Log in"))
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )
