package dev.cheleb.angband.web.app.onboarding

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.GitHubOrganization
import dev.cheleb.angband.web.app.{ActionButton, GitHubReturn, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.OrganizationRequestEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

import scala.scalajs.js

/**
 * One organization an admin accepted someone to onboard
 * (plans/organization-requests.md): making Angband's App on GitHub, installing
 * it, then its state. GitHub sends the browser back here after each.
 */
object OnboardingPage:

  def apply(owner: String): HtmlElement =
    div(
      cls := "requests-page organizations-page",
      h1(s"Onboard $owner"),
      child <-- UserPages.forUsers(content(owner))
    )

  private def content(owner: String): HtmlElement =
    val back                     = GitHubReturn(owner, s"/${Pages.onboardings}/$owner")
    val found                    = Var(Option.empty[Option[GitHubOrganization]]) // None until asked
    val status                   = Var(Option.empty[String])
    val error                    = Var(Option.empty[String])
    def tell(failure: Throwable) = ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))

    val organization: RIO[BackendClient, Option[GitHubOrganization]] =
      OrganizationRequestEndpoint.mine(()).map { all =>
        val one = all.accepted.find(_.owner.equalsIgnoreCase(owner))
        found.set(Some(one))
        Session.onboarding.onNext(all.accepted.filter(OnboardingsPage.toFinish).map(_.owner))
        one
      }
    // angband-authz checks an installation within seconds.
    def watch(left: Int): RIO[BackendClient, Unit] =
      organization.flatMap {
        case Some(o) if o.state == "checking" && left > 0 => watch(left - 1).delay(2.seconds)
        case _                                            => ZIO.unit
      }
    div(
      onMountCallback(_ =>
        (back.carryOn(status.writer) *> watch(30) *> ZIO.succeed(if back.installed then status.set(None)))
          .catchAll(failure => ZIO.succeed(status.set(None)) *> tell(failure) *> organization.unit.catchAll(tell))
          .run
      ),
      p(a(href := s"/${Pages.onboardings}", "All your organizations")),
      child.maybe <-- status.signal.map(_.map(p(_))),
      ActionButton.errorText(error.signal),
      child <-- found.signal.distinct.map {
        case None          => p(s"Asking for $owner")
        case Some(None)    => p(s"No admin has accepted you to onboard $owner, or they took it back.")
        case Some(Some(o)) => step(o)
      }
    )

  private def step(o: GitHubOrganization): HtmlElement =
    div(
      cls := "admin-card",
      div(
        cls := "agent-head",
        UserPages.chip(tone(o.state), o.state),
        UserPages.outside(s"https://github.com/${o.owner}", "on GitHub")
      ),
      o.detail.map(d => p(cls := "request-when", d)),
      o.state match
        case "approved" =>
          div(
            p(
              "An admin accepted you. GitHub makes Angband's App there, and Angband keeps its key in the secret store: ",
              "nobody downloads it. Sign in to GitHub as an owner first."
            ),
            o.expiresAt.map { at =>
              val left = at.toInstant.toEpochMilli - js.Date.now().toLong
              p(
                cls := "request-when",
                s"Make it within ${UserPages.lasting(left.max(0))}, or an admin has to accept again."
              )
            },
            // The server's page, not one of the app's: see OrganizationsPage.add.
            div(
              cls := "request-actions",
              a(
                cls  := "scene-button",
                href := s"/${Pages.onboard}/${o.owner}?from=${Pages.onboardings}",
                rel  := "noopener",
                "Make the App on GitHub"
              )
            )
          )
        case "expired"    => p("The App wasn't made in time. Ask an admin to accept you again.")
        case "installing" =>
          div(
            p("The App is made. Install it on the repositories Angband may reach, then GitHub sends you back here."),
            o.installUrl.map(u =>
              div(
                cls := "request-actions",
                a(cls := "scene-button", href := u, rel := "noopener", "Install it on GitHub")
              )
            )
          )
        case "checking" => p("Angband checks the installation with GitHub.")
        case "ready"    =>
          p(
            s"Agents can work in ${o.owner}. ",
            a(href := s"/${Pages.agents}", "Start one"),
            ", or ",
            a(href := s"/${Pages.repositories}", "add a repository"),
            "."
          )
        case _ => p("Ask an admin: they see why, and can remove it to start again.")
    )

  def tone(state: String): String =
    state match
      case "ready"               => "good"
      case "refused" | "expired" => "bad"
      case _                     => "busy"
