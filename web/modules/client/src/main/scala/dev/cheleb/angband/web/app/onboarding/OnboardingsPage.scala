package dev.cheleb.angband.web.app.onboarding

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.GitHubOrganization
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.domain.registration.Registration
import dev.cheleb.angband.web.http.endpoints.OrganizationRequestEndpoint
import dev.cheleb.angband.web.organizationrequest.*
import dev.cheleb.ziotapir.*
import org.scalajs.dom
import zio.*

/**
 * The GitHub organizations someone asks Angband to work in
 * (plans/organization-requests.md): what they asked for, what an admin accepted
 * them to onboard, and asking. GitHub sends the browser back here once it was
 * asked whether they own one.
 */
object OnboardingsPage:

  def apply(): HtmlElement =
    div(
      cls := "requests-page organizations-page",
      h1("Your organizations"),
      child <-- UserPages.forUsers(content())
    )

  /** Why the last request wasn't made; the address is cleaned at once. */
  private def failure(): Option[String] =
    val why = Option(dom.URLSearchParams(dom.window.location.search).get(AskFailure.parameter))
    if why.isDefined then dom.window.history.replaceState(null, "", s"/${Pages.onboardings}")
    why.map(AskFailure.named(_).getOrElse(AskFailure.Unavailable).message)

  private def content(): HtmlElement =
    val found   = Var(Option.empty[MyOnboardings])
    val error   = Var(Option.empty[String])
    val refused = failure()
    // An admin's answer shows without reloading; the menu's count follows what is to be finished.
    val seen = found.writer.contramapSome[MyOnboardings]
    val load = OrganizationRequestEndpoint.mine(()).map(seen.onNext)
    div(
      UserPages.readAgain(OrganizationRequestEndpoint.mine(()), seen, error.writer),
      found.signal
        .map(_.map(_.accepted.filter(toFinish).map(_.owner)))
        .changes
        .collect { case Some(owners) => owners }
        .distinct --> Session.onboarding,
      p(
        cls := "request-when",
        "A GitHub organization you own, where agents could work. An admin accepts, then you make Angband's App there."
      ),
      refused.map(why => p(cls := "scene-error", role := "alert", why)),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.combineWith(error.signal).map {
        case (None, None)                                 => Some(p("Asking for your organizations"))
        case (Some(m), _) if m == MyOnboardings(Nil, Nil) => Some(p(cls := "request-when", "None yet."))
        case _                                            => None
      },
      ul(children <-- found.signal.map(_.fold(Nil)(_.accepted)).split(_.owner)((_, _, o) => accepted(o))),
      ul(children <-- found.signal.map(_.fold(Nil)(_.requests)).split(_.id)((_, _, r) => asked(r, load))),
      Forms.opening("Ask for an organization")(ask())
    )

  private[onboarding] def toFinish(o: GitHubOrganization): Boolean = o.state == "approved" || o.state == "installing"

  private def accepted(organization: Signal[GitHubOrganization]): HtmlElement =
    li(
      cls := "organization-line",
      child <-- organization.distinct.map(o =>
        div(
          cls := "agent-head",
          h2(a(href := s"/${Pages.onboardings}/${o.owner}", o.owner)),
          UserPages.chip(OnboardingPage.tone(o.state), o.state),
          if toFinish(o) then a(href := s"/${Pages.onboardings}/${o.owner}", "Finish onboarding it") else emptyNode
        )
      )
    )

  private def asked(request: Signal[MyOrganizationRequest], load: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    li(
      child <-- request.distinct.map(r =>
        div(
          div(
            cls := "agent-head",
            h2(r.owner),
            if r.refused then UserPages.chip("bad", "refused") else UserPages.chip("busy", "waiting")
          ),
          p(
            cls := "request-when",
            if r.refused then r.reason.fold("An admin refused, and gave no reason.")(why => s"An admin refused: $why")
            else s"You asked on ${r.requestedAt.toLocalDate}. An admin has to accept."
          ),
          div(
            cls := "request-actions",
            ActionButton(OrganizationRequestEndpoint.forget(r.id) *> load, error.writer)(
              cls        := "scene-button secondary",
              aria.label := s"${if r.refused then "Dismiss" else "Take back"} ${r.owner}",
              if r.refused then "Dismiss" else "Take it back"
            )
          )
        )
      ),
      ActionButton.errorText(error.signal)
    )

  private def ask(): HtmlElement =
    val owner   = Var("")
    val message = Var("")
    val error   = Var(Option.empty[String])
    div(
      cls := "organization-add",
      p(
        cls := "request-when",
        "GitHub asks you to let Angband read your organizations: only to check, once, that you own this one. ",
        "If the organization blocks such apps, an admin decides without it."
      ),
      Forms.field(
        "GitHub organization",
        input(cls := "scene-field", controlled(value <-- owner.signal, onInput.mapToValue --> owner.writer))
      ),
      Forms.field(
        "A message for the admins (optional)",
        input(
          cls       := "scene-field",
          maxLength := Registration.maxMessageLength,
          controlled(value <-- message.signal, onInput.mapToValue --> message.writer)
        )
      ),
      div(
        cls := "request-actions",
        ActionButton(
          OrganizationRequestEndpoint
            .ask(NewOrganizationRequest(owner.now().trim, Some(message.now())))
            .map(page => dom.window.location.assign(page.url)),
          error.writer
        )(cls := "scene-button", "Continue on GitHub")
      ),
      ActionButton.errorText(error.signal)
    )
