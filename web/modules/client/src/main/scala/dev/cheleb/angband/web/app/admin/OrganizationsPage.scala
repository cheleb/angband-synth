package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.OrganizationEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom
import zio.*

import scala.scalajs.js.URIUtils.encodeURIComponent

/**
 * The GitHub organizations Angband works in, for the admins (step 14e):
 * onboarding one through GitHub's App manifest flow, removing one onboarded
 * here, and linking any to an Anthropic organization (step 16c), which admins
 * add and remove here too (step 17e). angband-api decides who may, at each
 * call.
 */
object OrganizationsPage:

  def apply(): HtmlElement =
    page(Pages.organizations)(list())

  /**
   * `organizations/<owner>`: where GitHub sends the browser back, with its code
   * once it made the App, then with the installation's ID once it's installed.
   */
  def one(owner: String): HtmlElement =
    page(Pages.organizations)(returned(owner))

  private def page(current: String)(content: => HtmlElement): HtmlElement =
    div(
      cls := "requests-page organizations-page",
      h1("Organizations"),
      AdminNav(current),
      child <-- Session.state.map {
        case Session.State.Checking                              => p("Asking the server who you are")
        case Session.State.Unreachable                           => p("Angband doesn't answer: try again later.")
        case Session.State.Known(Some(account)) if account.admin => content
        case _                                                   => p("This page is for Angband's admins.")
      }
    )

  private def list(): HtmlElement =
    val found     = Var(Option.empty[List[GitHubOrganization]])
    val anthropic = Var(List.empty[AnthropicOrganization])
    val error     = Var(Option.empty[String])
    val load      = OrganizationEndpoint.list(()).map(all => found.set(Some(all)))
    val choices   = OrganizationEndpoint.anthropicOrganizations(()).map(anthropic.set)
    div(
      onMountCallback(_ =>
        (load *> choices).catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None => Some(p("Asking for the organizations"))
        case _    => None
      },
      ul(
        children <-- found.signal
          .map(_.getOrElse(Nil))
          .split(_.owner)((_, _, o) => li(child <-- o.map(item(_, anthropic.signal, load))))
      ),
      add(),
      anthropicOrganizations(anthropic, load)
    )

  private def item(
    o: GitHubOrganization,
    anthropic: Signal[List[AnthropicOrganization]],
    load: RIO[BackendClient, Unit]
  ): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "user-item organization-item",
      div(
        cls := "agent-head",
        h2(UserPages.outside(s"https://github.com/${o.owner}", o.owner)),
        UserPages.chip(tone(o.state), o.state),
        if o.managed then UserPages.chip("", "onboarded here") else UserPages.chip("", "configured")
      ),
      o.detail.map(d => p(cls := "request-when", d)),
      p(
        cls := "request-when",
        List(o.app.map(a => s"App $a"), o.installationId.map(i => s"installation $i")).flatten.mkString(", ")
      ),
      o.installUrl.map(u => p(UserPages.outside(u, "Install its App on GitHub"), ", then GitHub sends you back here.")),
      claude(o, anthropic, load, error.writer),
      ActionButton.errorText(error.signal),
      Option.when(o.managed)(
        Forms.asking("Remove", error.writer)(
          p(
            strong(o.owner),
            ": its agents and runs lose GitHub at once. Its App's key stays in the secret store (an operator's ",
            code("scripts/store.sh delete-app-key"),
            "), and the App on GitHub."
          )
        )(
          ActionButton(OrganizationEndpoint.remove(o.owner) *> load, error.writer)(
            cls := "scene-button",
            s"Remove ${o.owner}"
          )
        )
      )
    )

  /**
   * Where its Claude access (`federated`) comes from: an Anthropic organization
   * an admin links it to, among the ready ones, or none (step 16c). An old
   * catalog's own installation has no link (step 17): its detail says what it
   * has, until an operator makes it an object like the others.
   */
  private def claude(
    o: GitHubOrganization,
    anthropic: Signal[List[AnthropicOrganization]],
    load: RIO[BackendClient, Unit],
    error: Observer[Option[String]]
  ): HtmlElement =
    o.anthropic.fold(
      div(
        cls := "organization-anthropic",
        p(cls := "request-when", "Claude, the organization's access: ", strong("the catalog's, as said above"))
      )
    )(link => linked(o, link, anthropic, load, error))

  private def linked(
    o: GitHubOrganization,
    link: AnthropicLink,
    anthropic: Signal[List[AnthropicOrganization]],
    load: RIO[BackendClient, Unit],
    error: Observer[Option[String]]
  ): HtmlElement =
    val current = link.name.getOrElse("")
    val chosen  = Var(current)
    val text    = link.state match
      case "none" => "none: only people's own subscriptions here"
      case state  => s"${link.name.getOrElse("")} ($state)" + link.detail.fold("")(d => s": $d")
    div(
      cls := "organization-anthropic",
      p(cls := "request-when", "Claude, the organization's access: ", strong(text)),
      div(
        child <-- anthropic.map { all =>
          val ready = all.filter(_.state == "ready").map(a => a.name -> a.name)
          Forms.field(
            "Its Anthropic organization",
            Forms.choice(("" -> "none") :: ready, chosen)
          )
        },
        child <-- chosen.signal.map { c =>
          if c == current then emptyNode
          else
            ActionButton(
              OrganizationEndpoint.anthropic((o.owner, AnthropicChoice(Option(c).filter(_.nonEmpty)))) *> load,
              error
            )(cls := "scene-button", if c.isEmpty then s"Unlink ${o.owner}" else s"Link ${o.owner} to $c")
        }
      )
    )

  /**
   * The Anthropic organizations (step 17e): each one's check, by angband-authz,
   * and the organizations linked to it; one added here and linked by none may
   * be removed. Adding one needs its IDs, from its Anthropic Console, where its
   * admins have set up a federation rule that trusts this cluster: without it,
   * it's only refused.
   */
  private def anthropicOrganizations(
    anthropic: Var[List[AnthropicOrganization]],
    load: RIO[BackendClient, Unit]
  ): HtmlElement =
    val reload: RIO[BackendClient, Unit] = OrganizationEndpoint.anthropicOrganizations(()).map(anthropic.set)
    div(
      cls := "user-federated organization-anthropics",
      h2("Anthropic organizations"),
      p(
        cls := "request-when",
        "Where an organization's Claude access (federated) comes from. Each one's admins set up, in its Anthropic ",
        "Console, a federation rule that trusts this cluster; then an Angband admin adds it here, and links ",
        "organizations to it, above."
      ),
      ul(
        children <-- anthropic.signal.split(_.name)((_, _, a) => li(child <-- a.map(anthropicItem(_, reload *> load))))
      ),
      child.maybe <-- anthropic.signal.map(all => Option.when(all.isEmpty)(p(cls := "request-when", "None yet."))),
      addAnthropic(reload)
    )

  private def anthropicItem(a: AnthropicOrganization, reload: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "user-item anthropic-item",
      div(
        cls := "agent-head",
        h2(a.name),
        UserPages.chip(tone(a.state), a.state),
        if a.managed then UserPages.chip("", "added here") else UserPages.chip("", "configured")
      ),
      a.detail.map(d => p(cls := "request-when", d)),
      p(
        cls := "request-when",
        if a.linkedBy.isEmpty then "Linked by no organization." else s"Linked by ${a.linkedBy.mkString(", ")}."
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

  private def addAnthropic(reload: RIO[BackendClient, Unit]): HtmlElement =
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
      cls := "anthropic-add",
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

  /**
   * Onboarding one: `onboard/<owner>` is a page of its own, which posts
   * Angband's App manifest to GitHub.
   */
  private def add(): HtmlElement =
    val owner   = Var("")
    val appName = Var("")
    val target  = owner.signal.combineWith(appName.signal).map { (o, n) =>
      val org = o.trim
      Option.when(OrganizationRules.login.matches(org) && n.trim.length <= GitHubOrganization.appNameMax)(
        s"/${Pages.onboard}/$org" + Option(n.trim)
          .filter(_.nonEmpty)
          .fold("")(a => s"?appName=${encodeURIComponent(a)}")
      )
    }
    div(
      cls := "user-federated organization-add",
      h2("Onboard an organization"),
      p(
        cls := "request-when",
        "GitHub makes Angband's App there, and Angband keeps its key in the secret store: nobody downloads it. ",
        "You need to be an owner of the organization on GitHub."
      ),
      Forms.field(
        "GitHub organization",
        input(cls := "scene-field", controlled(value <-- owner.signal, onInput.mapToValue --> owner.writer))
      ),
      Forms.field(
        "The App's name on GitHub (optional)",
        input(
          cls         := "scene-field",
          placeholder := "angband-<organization>",
          maxLength   := GitHubOrganization.appNameMax,
          controlled(value <-- appName.signal, onInput.mapToValue --> appName.writer)
        )
      ),
      child <-- target.map {
        // The server's page, not one of the app's: frontroute's LinkHandler takes any same-origin link without a
        // rel (or rel="replace") as a route of its own, and the router has no onboard/<org>.
        case Some(href) =>
          a(cls := "scene-button", com.raquo.laminar.api.L.href := href, rel := "noopener", "Continue on GitHub")
        case None => span(cls := "request-when", "A GitHub organization's login, then continue on GitHub.")
      }
    )

  /**
   * GitHub's redirects: the code (`code`, `state`), then the installation
   * (`installation_id`). The address is cleaned at once: a reload doesn't send
   * them again.
   */
  private def returned(owner: String): HtmlElement =
    val params                      = dom.URLSearchParams(dom.window.location.search)
    def got(name: String)           = Option(params.get(name)).filter(_.nonEmpty)
    val (code, state, installation) = (got("code"), got("state"), got("installation_id"))
    if code.isDefined || installation.isDefined then
      dom.window.history.replaceState(null, "", s"/${Pages.organizations}/$owner")
    val status                           = Var(Option.empty[String])
    val error                            = Var(Option.empty[String])
    val effect: RIO[BackendClient, Unit] = (code, state, installation) match
      case (Some(c), Some(s), _) =>
        ZIO.succeed(status.set(Some("Angband keeps the App's key…"))) *>
          OrganizationEndpoint.app((owner, GitHubCode(c, s))).flatMap { o =>
            o.installUrl match
              case Some(u) =>
                ZIO.succeed {
                  status.set(Some("The App is made and its key kept. Now install it, on GitHub…"))
                  dom.window.location.assign(u)
                }
              case None => ZIO.succeed(status.set(Some(s"${o.owner}: ${o.state}")))
          }
      case (_, _, Some(id)) =>
        ZIO.succeed(status.set(Some("Angband checks the installation…"))) *>
          OrganizationEndpoint.installation((owner, GitHubInstallation(id))) *> watch(owner, status)
      case _ => watch(owner, status)
    div(
      onMountCallback(_ =>
        effect.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      h2(owner),
      child.maybe <-- status.signal.map(_.map(p(_))),
      ActionButton.errorText(error.signal),
      p(a(href := s"/${Pages.organizations}", "All the organizations"))
    )

  /**
   * angband-authz checks an installation within seconds: its state until then.
   */
  private def watch(owner: String, status: Var[Option[String]]): RIO[BackendClient, Unit] =
    def once(left: Int): RIO[BackendClient, Unit] =
      OrganizationEndpoint.list(()).flatMap { all =>
        all.find(_.owner.equalsIgnoreCase(owner)) match
          case None    => ZIO.succeed(status.set(Some(s"Angband doesn't know $owner.")))
          case Some(o) =>
            val text = s"${o.owner}: ${o.state}" + o.detail.fold("")(d => s" ($d)")
            ZIO.succeed(status.set(Some(text))) *>
              (if o.state == "checking" && left > 0 then once(left - 1).delay(2.seconds) else ZIO.unit)
      }
    once(30)

  private def tone(state: String): String =
    state match
      case "ready"   => "good"
      case "refused" => "bad"
      case _         => "busy"

/**
 * A GitHub login, as angband-api takes it.
 */
object OrganizationRules:
  val login = "^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$".r
