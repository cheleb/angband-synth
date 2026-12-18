package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.app.{ActionButton, Session}
import dev.cheleb.angband.web.domain.registration.Registration
import dev.cheleb.angband.web.http.endpoints.RegistrationEndpoint
import dev.cheleb.angband.web.registration.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Who asks to join, for the admins. The server refuses anyone else: hiding the
 * page from them is only a courtesy.
 */
object RequestsPage:

  def apply(): HtmlElement =
    div(
      cls := "requests-page",
      h1("Who asks to join"),
      AdminNav(Pages.requests),
      child <-- Session.state.map {
        case Session.State.Checking                              => p("Asking the server who you are")
        case Session.State.Unreachable                           => p("Angband doesn't answer: try again later.")
        case Session.State.Known(Some(account)) if account.admin => requests()
        case _                                                   => p("This page is for Angband's admins.")
      }
    )

  private def requests(): HtmlElement =
    val waiting = Var(Option.empty[List[WaitingPerson]])
    val error   = Var(Option.empty[String])
    val load    = RegistrationEndpoint.waiting(()).map(people => waiting.set(Some(people)))
    div(
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      ActionButton.errorText(error.signal),
      child.maybe <-- waiting.signal.map(_.filter(_.isEmpty).map(_ => p("Nobody is waiting."))),
      ul(children <-- waiting.signal.map(_.getOrElse(Nil)).split(_.githubId)((_, person, _) => request(person, load)))
    )

  private def request(person: WaitingPerson, load: RIO[BackendClient, Unit]): HtmlElement =
    val error  = Var(Option.empty[String])
    val reason = Var("")
    li(
      h2(a(href := s"https://github.com/${person.github}", target := "_blank", rel := "noreferrer", person.github)),
      p(cls := "request-when", s"GitHub account ${person.githubId}, since ${person.requestedAt.toLocalDate}"),
      p(cls := "request-message", person.message.getOrElse("No message.")),
      label(
        "Why not, if you refuse (optional, they will read it)",
        input(
          cls       := "scene-field",
          maxLength := Registration.maxMessageLength,
          controlled(value <-- reason.signal, onInput.mapToValue --> reason.writer)
        )
      ),
      div(
        cls := "request-actions",
        ActionButton(RegistrationEndpoint.approve(person.githubId) *> load, error.writer)(
          cls        := "scene-button",
          aria.label := s"Approve ${person.github}",
          "Approve"
        ),
        ActionButton(
          RegistrationEndpoint.refuse((person.githubId, Refusal(Some(reason.now())))) *> load,
          error.writer
        )(cls := "scene-button secondary", aria.label := s"Refuse ${person.github}", "Refuse")
      ),
      ActionButton.errorText(error.signal)
    )
