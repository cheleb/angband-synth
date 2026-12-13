package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.app.{ActionButton, ServerStatus, Session}
import dev.cheleb.angband.web.domain.registration.Registration
import dev.cheleb.ziotapir.laminar.*

/**
 * Asking to join, then where that stands. GitHub says who it is: only a message
 * to the admins is asked for, and it's optional. The panel stands below the
 * painted title of the home page scene (`/img/angband.webp`). See the "Scene
 * pages" section of `style.css`.
 */
object RegisterPage:

  def apply(): HtmlElement =
    val message = Var("")
    val error   = Var(Option.empty[String])
    div(
      cls := "scene-page register-page",
      div(
        cls := "scene",
        div(
          cls := "register-panel",
          children <-- Session.state.map {
            case Session.State.Checking             => List(h1("Ask to join"), p("Asking the server who you are"))
            case Session.State.Unreachable          => List(h1("Ask to join"), p("Angband doesn't answer: try again later."))
            case Session.State.Known(None)          => newcomer(message, error)
            case Session.State.Known(Some(account)) => known(account, message, error)
          },
          ActionButton.errorText(error.signal)
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )

  private def newcomer(message: Var[String], error: Var[Option[String]]): List[HtmlElement] =
    List(
      h1("Ask to join"),
      p("An admin lets you in. Until then, you can't start agents."),
      messageField(message),
      GithubButton("Continue with GitHub", error.writer, Some(JoinRequest(Some(message.now())))),
      p("A user already? ", a(href := s"/${Pages.login}", "Log in"))
    )

  private def known(account: Account, message: Var[String], error: Var[Option[String]]): List[HtmlElement] =
    account.standing match
      case Standing.Stranger =>
        List(
          h1(s"Welcome, ${account.github}"),
          p("You aren't a user yet. An admin lets you in."),
          messageField(message),
          ActionButton(Session.ask(Some(message.now())), error.writer)(cls := "scene-button", "Ask to join"),
          notYou(error)
        )
      case Standing.Waiting =>
        List(
          h1(s"Waiting, ${account.github}"),
          p(
            s"You asked to join${account.askedAt.fold("")(at => s" on ${at.toLocalDate}")}. An admin has to let you in.",
            // Somebody's yes shows without reloading the page.
            EventStream.periodic(20_000, resetOnStop = true).drop(1) --> (_ => Session.refresh.run)
          ),
          notYou(error)
        )
      case Standing.Approved =>
        List(
          h1(s"You're in, ${account.github}"),
          p("An admin said yes. Log in once more, as a user."),
          GithubButton("Log in with GitHub", error.writer)
        )
      case Standing.Refused =>
        List(
          h1(s"Not this time, ${account.github}"),
          p("An admin refused your request."),
          p(account.reason.fold("They gave no reason.")(reason => s"They said: $reason")),
          notYou(error)
        )
      case Standing.Suspended =>
        List(h1(s"Suspended, ${account.github}"), p("An admin has suspended your account."), notYou(error))
      case Standing.User =>
        List(
          h1(s"Welcome back, ${account.github}"),
          p("You're a user already."),
          a(cls := "scene-button", href := s"/${Pages.profile}", "Profile")
        )

  private def messageField(message: Var[String]): HtmlElement =
    label(
      "A message for the admins (optional)",
      textArea(
        cls         := "scene-field",
        maxLength   := Registration.maxMessageLength,
        placeholder := "Who you are, what you would like to do",
        controlled(value <-- message.signal, onInput.mapToValue --> message.writer)
      )
    )

  private def notYou(error: Var[Option[String]]): HtmlElement =
    p("Not you? ", ActionButton(Session.logOut, error.writer)(cls := "link-button", "Sign out"))
