package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, UserPages}
import dev.cheleb.angband.web.http.endpoints.OrganizationEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Who gives the agents their model, for the admins: the Anthropic organizations
 * (step 17e), each with its check, by angband-authz, and the GitHub
 * organizations linked to it (on `OrganizationsPage`); one added here and
 * linked by none may be removed. Adding one needs its IDs, from its Anthropic
 * Console, where its admins have set up a federation rule that trusts this
 * cluster: without it, it's only refused.
 */
object HarnessPage:

  def apply(): HtmlElement =
    OrganizationsPage.page("Harness", Pages.harness)(list())

  private def list(): HtmlElement =
    val found                            = Var(Option.empty[List[AnthropicOrganization]])
    val error                            = Var(Option.empty[String])
    val reload: RIO[BackendClient, Unit] =
      OrganizationEndpoint.anthropicOrganizations(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ =>
        reload.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      h2("Claude: Anthropic organizations"),
      p(
        cls := "request-when",
        "Where a GitHub organization's Claude access (federated) comes from. Each one's admins set up, in its ",
        "Anthropic Console, a federation rule that trusts this cluster; then an Angband admin adds it here, and ",
        "links GitHub organizations to it, in ",
        a(href := s"/${Pages.organizations}", "Organizations"),
        "."
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None                     => Some(p("Asking for the Anthropic organizations"))
        case Some(all) if all.isEmpty => Some(p(cls := "request-when", "None yet."))
        case _                        => None
      },
      ul(
        children <-- found.signal
          .map(_.getOrElse(Nil))
          .split(_.name)((_, _, a) => li(child <-- a.map(item(_, reload))))
      ),
      add(reload)
    )

  private def item(a: AnthropicOrganization, reload: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "user-item anthropic-item",
      div(
        cls := "agent-head",
        h2(a.name),
        UserPages.chip(OrganizationsPage.tone(a.state), a.state),
        if a.managed then UserPages.chip("", "added here") else UserPages.chip("", "configured")
      ),
      a.detail.map(d => p(cls := "request-when", d)),
      p(
        cls := "request-when",
        if a.linkedBy.isEmpty then "Linked by no GitHub organization." else s"Linked by ${a.linkedBy.mkString(", ")}."
      ),
      ActionButton.errorText(error.signal),
      Option.when(a.managed && a.linkedBy.isEmpty)(
        Forms.asking("Remove", error.writer)(
          p(
            strong(a.name),
            ": Angband forgets it. Its federation rule stays in its Anthropic Console, for its admins to delete."
          )
        )(
          ActionButton(OrganizationEndpoint.removeAnthropic(a.name) *> reload, error.writer)(
            cls := "scene-button",
            s"Remove ${a.name}"
          )
        )
      )
    )

  private def add(reload: RIO[BackendClient, Unit]): HtmlElement =
    val name           = Var("")
    val orgId          = Var("")
    val rule           = Var("")
    val wrkspc         = Var("")
    val svac           = Var("")
    val status         = Var(Option.empty[String])
    val error          = Var(Option.empty[String])
    def opt(v: String) = Option(v.trim).filter(_.nonEmpty)
    val asked          = name.signal
      .combineWith(orgId.signal, rule.signal, wrkspc.signal, svac.signal)
      .map((n, o, r, w, s) => AnthropicNew(n.trim, o.trim, r.trim, opt(w), opt(s)))
    def text(label: String, v: Var[String], hint: String = "") =
      Forms.field(
        label,
        input(
          cls         := "scene-field",
          placeholder := hint,
          controlled(value <-- v.signal, onInput.mapToValue --> v.writer)
        )
      )
    // angband-authz asks Anthropic within seconds: its state until then.
    def watch(n: String, left: Int): RIO[BackendClient, Unit] =
      OrganizationEndpoint.anthropicOrganizations(()).flatMap { all =>
        all.find(_.name == n) match
          case Some(a) if a.state == "checking" && left > 0 => watch(n, left - 1).delay(2.seconds)
          case Some(a)                                      =>
            ZIO.succeed(status.set(Some(s"${a.name}: ${a.state}" + a.detail.fold("")(d => s" ($d)")))) *> reload
          case None => reload
      }
    div(
      cls := "organization-add",
      h2("Add an Anthropic organization"),
      text("Its name, in Angband", name, "acme"),
      text("Organization ID", orgId),
      text("Federation rule ID", rule, "fdrl_…"),
      text("Workspace ID (optional)", wrkspc, "wrkspc_…"),
      text("Service account ID (optional)", svac, "svac_…"),
      child.maybe <-- status.signal.map(_.map(p(cls := "request-when", _))),
      ActionButton.errorText(error.signal),
      child <-- asked.map { a =>
        AnthropicNew.problem(a) match
          case Some(why) => span(cls := "request-when", s"Missing: $why.")
          case None      =>
            ActionButton(
              ZIO.succeed(status.set(Some(s"${a.name}: angband-authz asks Anthropic…"))) *>
                OrganizationEndpoint.addAnthropic(a) *> reload *>
                ZIO.succeed(List(name, orgId, rule, wrkspc, svac).foreach(_.set(""))) *> watch(a.name, 30),
              error.writer
            )(cls := "scene-button", s"Add ${a.name}")
      }
    )
