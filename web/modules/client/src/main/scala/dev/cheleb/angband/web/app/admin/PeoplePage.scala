package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.{OrganizationEndpoint, UserEndpoint}
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Everyone, for the admins. Those who ask to join come first (`JoinRequests`),
 * then Angband's users: suspend one, let one back in, grant one the GitHub
 * organizations they work in, and the organization's Claude and Gemini access
 * there. angband-api decides who may, at each call: hiding the page from others
 * is a courtesy.
 */
object PeoplePage:

  def apply(): HtmlElement =
    div(
      cls := "requests-page users-page",
      h1("People"),
      AdminNav(Pages.users),
      child <-- Session.state.map {
        case Session.State.Checking                              => p("Asking the server who you are")
        case Session.State.Unreachable                           => p("Angband doesn't answer: try again later.")
        case Session.State.Known(Some(account)) if account.admin => users()
        case _                                                   => p("This page is for Angband's admins.")
      }
    )

  private def users(): HtmlElement =
    val found = Var(Option.empty[List[Member]])
    val error = Var(Option.empty[String])
    val known = Var(List.empty[String]) // the organizations Angband works in
    val load  = UserEndpoint.list(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      onMountCallback(_ =>
        OrganizationEndpoint
          .list(())
          .map(all => known.set(all.map(_.owner)))
          .catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure)))))
          .run
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None      => Some(p("Asking for the users"))
        case Some(Nil) => Some(p("There is nobody yet."))
        case _         => None
      },
      JoinRequests(load),
      ul(
        children <-- found.signal.map(_.getOrElse(Nil)).split(_.id)((_, _, member) => item(member, known.signal, load))
      )
    )

  private def item(member: Signal[Member], known: Signal[List[String]], load: RIO[BackendClient, Unit]): HtmlElement =
    li(child <-- member.map(one(_, known, load)))

  private def one(member: Member, known: Signal[List[String]], load: RIO[BackendClient, Unit]): HtmlElement =
    val error               = Var(Option.empty[String])
    def make(state: String) = UserEndpoint.change((member.id, MemberChange(state))) *> load
    div(
      cls := "user-item",
      div(
        cls := "agent-head",
        h2(UserPages.outside(s"https://github.com/${member.github}", member.github)),
        UserPages.chip(tone(member.state), member.state),
        Option.when(member.you)(UserPages.chip("", "you"))
      ),
      p(cls := "request-when", s"GitHub account ${member.githubId}"),
      ActionButton.errorText(error.signal),
      if member.you then p(cls := "request-when", "Another admin changes your state, not you.")
      else
        member.state match
          case "active" =>
            Forms.asking("Suspend", error.writer)(
              p(
                strong(member.github),
                " is refused from their next call, here and on the command line. Their agents stay; ",
                "they can be let back in."
              )
            )(ActionButton(make("suspended"), error.writer)(cls := "scene-button", s"Suspend ${member.github}"))
          case "suspended" =>
            div(
              cls := "request-actions",
              ActionButton(make("active"), error.writer)(cls := "scene-button", "Let back in")
            )
          case "pending" =>
            div(
              cls := "request-actions",
              ActionButton(make("active"), error.writer)(cls := "scene-button", "Approve")
            )
          case _ => emptyNode
      ,
      Option.when(member.state != "pending")(organizations(member, known, load))
    )

  /**
   * The GitHub organizations they work in, each with what the organization's
   * Claude and Gemini access covers there, and granting one of those Angband
   * works in (plans/granted-organizations.md).
   */
  private def organizations(
    member: Member,
    known: Signal[List[String]],
    load: RIO[BackendClient, Unit]
  ): HtmlElement =
    val error  = Var(Option.empty[String])
    val chosen = Var("")
    val left   = known.map(_.filterNot(member.worksIn))
    def grant  = chosen.now() match
      case ""    => ZIO.succeed(error.set(Some("Which organization?")))
      case owner => UserEndpoint.grant((member.id, owner)) *> load
    div(
      cls := "grants",
      h3("Works in"),
      if member.organizations.isEmpty then
        p(cls := "request-when", "No organization yet: they start nothing until one is granted.")
      else
        ul(
          member.organizations.map(o => Grants.row(member, o, load)(a(href := s"/${Pages.organizations}/$o", o)))
        )
      ,
      child.maybe <-- left.map(all =>
        Option.when(all.nonEmpty)(
          Forms.asking("Grant an organization", error.writer)(
            Forms.field("GitHub organization", Forms.choice(("" -> "Choose one") :: all.map(o => o -> o), chosen))
          )(ActionButton(grant, error.writer)(cls := "scene-button", s"Grant ${member.github}"))
        )
      ),
      ActionButton.errorText(error.signal)
    )

  private def tone(state: String): String =
    state match
      case "active"    => "good"
      case "suspended" => "bad"
      case _           => "busy"
