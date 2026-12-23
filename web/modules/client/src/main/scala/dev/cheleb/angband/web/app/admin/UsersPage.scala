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
 * Angband's users, for the admins: suspend one, let one back in, grant one the
 * organization's Claude access in a GitHub organization. angband-api decides
 * who may, at each call: hiding the page from others is a courtesy.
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
      ,
      Option.when(member.state != "pending")(federated(member, load))
    )

  /**
   * The organization's Claude access, by GitHub organization: what each grant
   * covers, taking one back, and granting one (step 15). Without a grant, the
   * user's agents and runs there use their own subscription.
   */
  private def federated(member: Member, load: RIO[BackendClient, Unit]): HtmlElement =
    val error                                    = Var(Option.empty[String])
    val owner                                    = Var("")
    val agents                                   = Var(true)
    val runs                                     = Var(false)
    def set(org: String, a: Boolean, r: Boolean) =
      UserEndpoint.federated((member.id, org, FederatedChange(a, r))) *> load
    def grant =
      val org = owner.now().trim
      if Federated.login.matches(org) then set(org, agents.now(), runs.now())
      else ZIO.fail(new IllegalArgumentException(s"“$org” isn't a GitHub organization's login"))
    div(
      cls := "user-federated",
      h3("The organization's Claude access"),
      if member.federated.isEmpty then
        p(cls := "request-when", "None: their agents and runs use their own subscription.")
      else
        ul(
          member.federated.map(f =>
            li(
              strong(f.owner),
              ": ",
              List(Option.when(f.agents)("agents"), Option.when(f.runs)("runs")).flatten.mkString(" and "),
              " ",
              ActionButton(set(f.owner, false, false), error.writer)(
                cls        := "scene-button secondary",
                aria.label := s"Take back ${member.github}'s access in ${f.owner}",
                "Take back"
              )
            )
          )
        )
      ,
      Forms.asking("Grant it in an organization", error.writer)(
        Forms.field(
          "GitHub organization",
          input(cls := "scene-field", controlled(value <-- owner.signal, onInput.mapToValue --> owner.writer))
        ),
        label(
          cls := "repository-field profile-check",
          input(typ := "checkbox", checked <-- agents.signal, onInput.mapToChecked --> agents.writer),
          span("Their agents")
        ),
        label(
          cls := "repository-field profile-check",
          input(typ := "checkbox", checked <-- runs.signal, onInput.mapToChecked --> runs.writer),
          span("The runs their labels start")
        )
      )(ActionButton(grant, error.writer)(cls := "scene-button", s"Grant ${member.github}")),
      ActionButton.errorText(error.signal)
    )

  private def tone(state: String): String =
    state match
      case "active"    => "good"
      case "suspended" => "bad"
      case _           => "busy"
