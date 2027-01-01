package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, UserPages}
import dev.cheleb.angband.web.domain.registration.Registration
import dev.cheleb.angband.web.http.endpoints.OrganizationRequestEndpoint
import dev.cheleb.angband.web.organizationrequest.WaitingOrganization
import dev.cheleb.angband.web.registration.Refusal
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Who asks to onboard an organization (plans/organization-requests.md), on top
 * of `OrganizationsPage`, and nothing when nobody does. The server refuses
 * anyone but an admin.
 */
object OrganizationRequests:

  /** `organizations` reads them again: accepting a request adds one. */
  def apply(organizations: RIO[BackendClient, Unit]): HtmlElement =
    val waiting = Var(Option.empty[List[WaitingOrganization]])
    val error   = Var(Option.empty[String])
    val load    = OrganizationRequestEndpoint.waiting(()).map(all => waiting.set(Some(all)))
    div(
      cls := "join-requests",
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      ActionButton.errorText(error.signal),
      child.maybe <-- waiting.signal.map(_.exists(_.nonEmpty)).distinct.map(Option.when(_)(h2("Asked for"))),
      ul(
        children <-- waiting.signal.map(_.getOrElse(Nil)).split(_.id)((_, r, _) => request(r, load, organizations))
      )
    )

  private def request(
    r: WaitingOrganization,
    load: RIO[BackendClient, Unit],
    organizations: RIO[BackendClient, Unit]
  ): HtmlElement =
    val error  = Var(Option.empty[String])
    val reason = Var("")
    li(
      div(
        cls := "agent-head",
        h2(UserPages.outside(s"https://github.com/${r.owner}", r.owner)),
        if r.verified then UserPages.chip("good", "owner, checked on GitHub")
        else UserPages.chip("busy", "not verified")
      ),
      p(cls := "request-when", s"Asked by ${r.github}, since ${r.requestedAt.toLocalDate}"),
      Option.unless(r.verified)(
        p(
          cls := "request-when",
          s"${r.owner} doesn't let GitHub tell Angband who owns it. Only someone who manages its Apps can go further."
        )
      ),
      p(cls := "request-message", r.message.getOrElse("No message.")),
      p(
        cls := "request-when",
        s"Accepted, ${r.github} has an hour to make Angband's App there, and may work in it: on their own Claude and ",
        "Gemini access, until you grant the organization's."
      ),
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
        ActionButton(OrganizationRequestEndpoint.accept(r.id) *> load *> organizations, error.writer)(
          cls        := "scene-button",
          aria.label := s"Accept ${r.github} for ${r.owner}",
          "Accept"
        ),
        ActionButton(
          OrganizationRequestEndpoint.refuse((r.id, Refusal(Some(reason.now())))) *> load,
          error.writer
        )(cls := "scene-button secondary", aria.label := s"Refuse ${r.github} for ${r.owner}", "Refuse")
      ),
      ActionButton.errorText(error.signal)
    )
