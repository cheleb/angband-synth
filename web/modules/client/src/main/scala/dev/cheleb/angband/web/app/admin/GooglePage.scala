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
 * Where Gemini's access comes from, for the admins: the Google Cloud projects
 * (step 18e), as `AnthropicPage` has the Anthropic organizations. Adding one
 * needs its IDs: its admins have set up a workload identity pool that trusts
 * this cluster, without which it's only refused.
 */
object GooglePage:

  def apply(): HtmlElement =
    OrganizationsPage.page("Google", Pages.google)(list())

  private def list(): HtmlElement =
    val found                            = Var(Option.empty[List[GoogleProject]])
    val error                            = Var(Option.empty[String])
    val reload: RIO[BackendClient, Unit] =
      OrganizationEndpoint.googleProjects(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ =>
        reload.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      h2("Google Cloud projects"),
      p(
        cls := "request-when",
        "Where a GitHub organization's Gemini access (federated) comes from: the project pays for it. Its admins ",
        "set up a workload identity pool that trusts this cluster; then an Angband admin adds the project here, ",
        "and links GitHub organizations to it, in ",
        a(href := s"/${Pages.organizations}", "Organizations"),
        "."
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None                     => Some(p("Asking for the Google Cloud projects"))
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

  private def item(a: GoogleProject, reload: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "user-item google-item",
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
            ": Angband forgets it. Its pool and roles stay in Google Cloud, for its admins to delete."
          )
        )(
          ActionButton(OrganizationEndpoint.removeGoogle(a.name) *> reload, error.writer)(
            cls := "scene-button",
            s"Remove ${a.name}"
          )
        )
      )
    )

  private def add(reload: RIO[BackendClient, Unit]): HtmlElement =
    val name      = Var("")
    val projectId = Var("")
    val number    = Var("")
    val pool      = Var("")
    val provider  = Var("")
    val status    = Var(Option.empty[String])
    val error     = Var(Option.empty[String])
    val asked     = name.signal
      .combineWith(projectId.signal, number.signal, pool.signal, provider.signal)
      .map((n, i, u, o, r) => GoogleNew(n.trim, i.trim, u.trim, o.trim, r.trim))
    def text(label: String, v: Var[String], hint: String = "") =
      Forms.field(
        label,
        input(
          cls         := "scene-field",
          placeholder := hint,
          controlled(value <-- v.signal, onInput.mapToValue --> v.writer)
        )
      )
    // angband-authz asks Google within seconds: its state until then.
    def watch(n: String, left: Int): RIO[BackendClient, Unit] =
      OrganizationEndpoint.googleProjects(()).flatMap { all =>
        all.find(_.name == n) match
          case Some(p) if p.state == "checking" && left > 0 => watch(n, left - 1).delay(2.seconds)
          case Some(p)                                      =>
            ZIO.succeed(status.set(Some(s"${p.name}: ${p.state}" + p.detail.fold("")(d => s" ($d)")))) *> reload
          case None => reload
      }
    div(
      cls := "organization-add",
      h2("Add a Google Cloud project"),
      text("Its name, in Angband", name, "acme"),
      text("Project ID", projectId),
      text("Project number", number),
      text("Workload identity pool ID", pool),
      text("The pool's provider ID", provider),
      child.maybe <-- status.signal.map(_.map(p(cls := "request-when", _))),
      ActionButton.errorText(error.signal),
      child <-- asked.map { g =>
        GoogleNew.problem(g) match
          case Some(why) => span(cls := "request-when", s"Missing: $why.")
          case None      =>
            ActionButton(
              ZIO.succeed(status.set(Some(s"${g.name}: angband-authz asks Google…"))) *>
                OrganizationEndpoint.addGoogle(g) *> reload *>
                ZIO.succeed(List(name, projectId, number, pool, provider).foreach(_.set(""))) *> watch(g.name, 30),
              error.writer
            )(cls := "scene-button", s"Add ${g.name}")
      }
    )
