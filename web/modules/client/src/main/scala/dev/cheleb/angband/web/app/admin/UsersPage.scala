package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.UserEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Angband's users, for the admins: suspend one, let one back in. angband-api
 * decides who may, at each call: hiding the page from others is a courtesy.
 */
object UsersPage:

  def apply(): HtmlElement =
    div(
      cls := "requests-page users-page",
      h1("Users"),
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
    val load  = UserEndpoint.list(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ => load.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map {
        case None      => Some(p("Asking for the users"))
        case Some(Nil) => Some(p("There is nobody yet."))
        case _         => None
      },
      ul(children <-- found.signal.map(_.getOrElse(Nil)).split(_.id)((_, _, member) => item(member, load)))
    )

  private def item(member: Signal[Member], load: RIO[BackendClient, Unit]): HtmlElement =
    li(child <-- member.map(one(_, load)))

  private def one(member: Member, load: RIO[BackendClient, Unit]): HtmlElement =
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
    )

  private def tone(state: String): String =
    state match
      case "active"    => "good"
      case "suspended" => "bad"
      case _           => "busy"
