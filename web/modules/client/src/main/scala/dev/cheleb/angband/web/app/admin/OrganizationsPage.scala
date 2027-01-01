package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.OrganizationEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

import scala.scalajs.js.URIUtils.encodeURIComponent

/**
 * The GitHub organizations Angband works in, for the admins (step 14e): one
 * line each, leading to its page (`OrganizationPage`), and onboarding one
 * through GitHub's App manifest flow. angband-api decides who may, at each
 * call.
 */
object OrganizationsPage:

  def apply(): HtmlElement =
    page("GitHub organizations", Pages.organizations)(list())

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
    val found = Var(Option.empty[List[GitHubOrganization]])
    val error = Var(Option.empty[String])
    val load  = OrganizationEndpoint.list(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      OrganizationRequests(load),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None                     => Some(p("Asking for the organizations"))
        case Some(all) if all.isEmpty => Some(p(cls := "request-when", "None yet."))
        case _                        => None
      },
      ul(children <-- found.signal.map(_.getOrElse(Nil).map(item))),
      Forms.opening("Onboard a GitHub organization")(add())
    )

  private def item(o: GitHubOrganization): HtmlElement =
    li(
      cls := "organization-line",
      div(
        cls := "agent-head",
        h2(a(href := s"/${Pages.organizations}/${o.owner}", o.owner)),
        UserPages.chip(tone(o.state), o.state),
        Option.unless(accepted(o))(
          span(cls := "request-when", s"Claude: ${o.anthropic.fold("the catalog's")(l => linked(l.name, l.state))}")
        ),
        o.google.map(l => span(cls := "request-when", s"Gemini: ${linked(l.name, l.state)}"))
      ),
      Option.when(o.state != "ready")(o.detail.map(d => p(cls := "request-when", d))).flatten
    )

  /** Its onboarder hasn't made its App: nothing works there yet. */
  private[admin] def accepted(o: GitHubOrganization): Boolean = o.state == "approved" || o.state == "expired"

  /** A link in a word: its name, and its state when it isn't ready. */
  private def linked(name: Option[String], state: String): String =
    name.fold("none")(n => if state == "ready" then n else s"$n ($state)")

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

  /** Their names, each leading to its page. */
  private[admin] def named(owners: List[String]): List[HtmlElement] =
    owners.zipWithIndex.map((o, i) => span(if i == 0 then "" else ", ", a(href := s"/${Pages.organizations}/$o", o)))

  private[admin] def tone(state: String): String =
    state match
      case "ready"               => "good"
      case "refused" | "expired" => "bad"
      case _                     => "busy"

/**
 * A GitHub login, as angband-api takes it.
 */
object OrganizationRules:
  val login = "^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$".r
