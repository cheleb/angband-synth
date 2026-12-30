package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.{OrganizationEndpoint, UserEndpoint}
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom
import zio.*

import scala.scalajs.js.URIUtils.encodeURIComponent

/**
 * The GitHub organizations Angband works in, for the admins (step 14e):
 * onboarding one through GitHub's App manifest flow, removing one onboarded
 * here, and linking any to an Anthropic organization (step 16c,
 * `AnthropicSection`) and to a Google Cloud project (step 18e,
 * `GoogleSection`). angband-api decides who may, at each call.
 */
object OrganizationsPage:

  def apply(): HtmlElement =
    page("GitHub organizations", Pages.organizations)(list())

  /**
   * `organizations/<owner>`: where GitHub sends the browser back, with its code
   * once it made the App, then with the installation's ID once it's installed.
   */
  def one(owner: String): HtmlElement =
    page("GitHub organizations", Pages.organizations)(returned(owner))

  private[admin] def page(title: String, current: String)(content: => HtmlElement): HtmlElement =
    div(
      cls := "requests-page organizations-page",
      h1(title),
      AdminNav(current),
      child <-- Session.state.map {
        case Session.State.Checking                              => p("Asking the server who you are")
        case Session.State.Unreachable                           => p("Angband doesn't answer: try again later.")
        case Session.State.Known(Some(account)) if account.admin => content
        case _                                                   => p("This page is for Angband's admins.")
      }
    )

  private def list(): HtmlElement =
    val found   = Var(Option.empty[List[GitHubOrganization]])
    val to      = Var(LinkedTo())
    val error   = Var(Option.empty[String])
    val load    = OrganizationEndpoint.list(()).map(all => found.set(Some(all)))
    val choices =
      OrganizationEndpoint.anthropicOrganizations(()).map(l => to.update(_.copy(anthropic = l))) *>
        OrganizationEndpoint.googleProjects(()).map(l => to.update(_.copy(google = l))) *>
        UserEndpoint.list(()).map(l => to.update(_.copy(users = Some(l))))
    div(
      onMountCallback(_ =>
        (load *> choices).catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None                     => Some(p("Asking for the organizations"))
        case Some(all) if all.isEmpty => Some(p(cls := "request-when", "None yet."))
        case _                        => None
      },
      ul(
        children <-- found.signal
          .map(_.getOrElse(Nil))
          .split(_.owner)((_, _, o) => li(child <-- o.map(item(_, to.signal, load))))
      ),
      add()
    )

  private def item(
    o: GitHubOrganization,
    to: Signal[LinkedTo],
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
      claude(o, to, load, error.writer),
      gemini(o, to, load, error.writer),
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
    all: Signal[LinkedTo],
    load: RIO[BackendClient, Unit],
    error: Observer[Option[String]]
  ): HtmlElement =
    o.anthropic.fold(
      div(
        cls := "organization-link",
        p(cls := "request-when", "Claude, the organization's access: ", strong("the catalog's, as said above"))
      )
    ) { l =>
      val text = "none: only people's own subscriptions here"
      linked(o, "Claude", "Its Anthropic organization", Link(l.name, l.state, l.detail), text)(
        all.map(_.anthropic.filter(_.state == "ready").map(_.name)),
        all.map(_.granted(o.owner)),
        to => OrganizationEndpoint.anthropic((o.owner, AnthropicChoice(to))) *> load,
        error
      )
    }

  /**
   * Where its Gemini access comes from: the same, with a Google Cloud project
   * (step 18e).
   */
  private def gemini(
    o: GitHubOrganization,
    all: Signal[LinkedTo],
    load: RIO[BackendClient, Unit],
    error: Observer[Option[String]]
  ): Option[HtmlElement] =
    o.google.map(l =>
      linked(
        o,
        "Gemini",
        "Its Google Cloud project",
        Link(l.name, l.state, l.detail),
        "none: only people's own keys here"
      )(
        all.map(_.google.filter(_.state == "ready").map(_.name)),
        all.map(_.granted(o.owner)),
        to => OrganizationEndpoint.google((o.owner, GoogleChoice(to))) *> load,
        error
      )
    )

  /** What an organization may be linked to, and the users: None until known. */
  final private case class LinkedTo(
    anthropic: List[AnthropicOrganization] = Nil,
    google: List[GoogleProject] = Nil,
    users: Option[List[Member]] = None
  ):
    def granted(owner: String): Option[List[String]] = users.map(Federated.grantedIn(owner, _))

  final private case class Link(name: Option[String], state: String, detail: Option[String])

  /**
   * One link. Making one gives access at once to everyone already granted the
   * organization's, so it names them, and offers no button until it can.
   */
  private def linked(o: GitHubOrganization, what: String, label: String, link: Link, none: String)(
    ready: Signal[List[String]],
    granted: Signal[Option[List[String]]],
    put: Option[String] => RIO[BackendClient, Unit],
    error: Observer[Option[String]]
  ): HtmlElement =
    val current = link.name.getOrElse("")
    val chosen  = Var(current)
    val text    =
      if link.state == "none" then none
      else s"$current (${link.state})" + link.detail.fold("")(d => s": $d")
    div(
      cls := "organization-link",
      p(cls := "request-when", s"$what, the organization's access: ", strong(text)),
      div(
        child <-- ready.map(all => Forms.field(label, Forms.choice(("" -> "none") :: all.map(n => n -> n), chosen))),
        child <-- chosen.signal.combineWith(granted).map {
          case (c, _) if c == current => emptyNode
          case ("", _)                =>
            ActionButton(put(None), error)(cls := "scene-button", s"Unlink ${o.owner} from $current")
          case (c, None)      => p(cls := "request-when", s"Asking who may use $c")
          case (c, Some(who)) =>
            div(
              p(
                cls := "request-when",
                if who.isEmpty then s"Nobody is granted ${o.owner}'s access yet: that's in People."
                else s"Already granted ${o.owner}'s access, so able to use $c at once: ${who.mkString(", ")}."
              ),
              ActionButton(put(Some(c)), error)(cls := "scene-button", s"Link ${o.owner} to $c")
            )
        }
      )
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
      cls := "organization-add",
      h2("Onboard a GitHub organization"),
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

  private[admin] def tone(state: String): String =
    state match
      case "ready"   => "good"
      case "refused" => "bad"
      case _         => "busy"

/**
 * A GitHub login, as angband-api takes it.
 */
object OrganizationRules:
  val login = "^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$".r
