package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.ActionButton
import dev.cheleb.angband.web.domain.registration.Registration
import dev.cheleb.angband.web.http.endpoints.RegistrationEndpoint
import dev.cheleb.angband.web.registration.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Who asks to join, on top of `PeoplePage`, and nothing when nobody does. The
 * server refuses anyone but an admin.
 */
object JoinRequests:

  /** `users` reads the users again: approving someone makes them one. */
  def apply(users: RIO[BackendClient, Unit]): HtmlElement =
    val waiting = Var(Option.empty[List[WaitingPerson]])
    val error   = Var(Option.empty[String])
    val load    = RegistrationEndpoint.waiting(()).map(people => waiting.set(Some(people)))
    div(
      cls := "join-requests",
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      ActionButton.errorText(error.signal),
      child.maybe <-- waiting.signal.map(_.exists(_.nonEmpty)).distinct.map(Option.when(_)(h2("Asking to join"))),
      ul(
        children <-- waiting.signal
          .map(_.getOrElse(Nil))
          .split(_.githubId)((_, person, _) => request(person, load, users))
      )
    )

  private def request(
    person: WaitingPerson,
    load: RIO[BackendClient, Unit],
    users: RIO[BackendClient, Unit]
  ): HtmlElement =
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
        ActionButton(RegistrationEndpoint.approve(person.githubId) *> load *> users, error.writer)(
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
