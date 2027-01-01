package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.Overview
import dev.cheleb.angband.web.app.ActionButton
import dev.cheleb.angband.web.http.endpoints.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * What needs an admin, each line leading to where it's dealt with: *Admin* in
 * the header leads here (plans/admin-ui.md). `Overview` decides what counts;
 * the lists are the other pages' own, read apart, so one that fails doesn't
 * hide the rest.
 */
object OverviewPage:

  def apply(): HtmlElement =
    OrganizationsPage.page("Overview", Pages.admin)(content())

  private def content(): HtmlElement =
    val overview = Var(Overview())

    def ask[A](list: RIO[BackendClient, A])(put: (Overview, Overview.Read[A]) => Overview): Modifier[HtmlElement] =
      onMountCallback(_ =>
        list
          .fold(failure => Left(ActionButton.messageOf(failure)), Right(_))
          .map(answer => overview.update(put(_, Some(answer))))
          .run
      )

    div(
      ask(RegistrationEndpoint.waiting(()).map(_.map(_.github)))((o, a) => o.copy(asking = a)),
      ask(UserEndpoint.list(()))((o, a) => o.copy(members = a)),
      ask(OrganizationEndpoint.list(()))((o, a) => o.copy(organizations = a)),
      ask(OrganizationEndpoint.anthropicOrganizations(()))((o, a) => o.copy(anthropic = a)),
      ask(OrganizationEndpoint.googleProjects(()))((o, a) => o.copy(google = a)),
      ask(AgentProfileEndpoint.list(()))((o, a) => o.copy(profiles = a)),
      ask(AgentImageEndpoint.list(()))((o, a) => o.copy(images = a)),
      ask(OrganizationRequestEndpoint.waiting(()))((o, a) => o.copy(asked = a)),
      child <-- overview.signal.map(show)
    )

  private def show(o: Overview): HtmlElement =
    val needs = o.needs
    div(
      Option.when(needs.nonEmpty)(
        div(
          cls := "admin-card needs",
          h2("Needs you"),
          ul(
            needs.map(n => li(a(href := s"/${n.page}", n.what), n.why.map(why => p(cls := "request-when", why))))
          )
        )
      ),
      Option.when(o.failures.nonEmpty)(
        div(
          cls := "admin-card",
          h2("Couldn't be read"),
          o.failures.map((what, why) => p(role := "alert", cls := "bad-text", s"$what: $why"))
        )
      ),
      p(
        cls := "overview-counts",
        if !o.complete then "Asking…"
        else if o.allIsWell then "All is well: "
        else "In all: ",
        Option.when(o.complete)(o.counts.mkString(", "))
      )
    )
