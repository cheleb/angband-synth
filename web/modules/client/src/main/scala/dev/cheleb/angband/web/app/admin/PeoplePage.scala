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
      Option.when(member.state != "pending")(organizations(member, known, load)),
      Option.when(member.state != "pending")(federated(member, load))
    )

  /**
   * The GitHub organizations they work in: taking one back, and granting one of
   * those Angband works in (plans/granted-organizations.md).
   */
  private def organizations(
    member: Member,
    known: Signal[List[String]],
    load: RIO[BackendClient, Unit]
  ): HtmlElement =
    val error  = Var(Option.empty[String])
    val chosen = Var("")
    val left   = known.map(_.filterNot(o => member.organizations.contains(o.toLowerCase)))
    def grant  = chosen.now() match
      case ""    => ZIO.succeed(error.set(Some("Which organization?")))
      case owner => UserEndpoint.grant((member.id, owner)) *> load
    div(
      cls := "user-federated",
      h3("Organizations"),
      if member.organizations.isEmpty then p(cls := "request-when", "None yet: grant those they work in.")
      else
        ul(
          member.organizations.map(o =>
            li(
              strong(o),
              " ",
              Forms.asking("Take back", error.writer)(
                p(
                  strong(member.github),
                  s" no longer works in $o, and loses the organization's Claude and Gemini access there at once."
                )
              )(
                ActionButton(UserEndpoint.revoke((member.id, o)) *> load, error.writer)(
                  cls := "scene-button",
                  s"Take back $o"
                )
              )
            )
          )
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

  /**
   * The organization's Claude and Gemini access (one grant for both, each only
   * where it's linked), in the organizations they are granted: what each grant
   * covers, taking one back, and granting one (step 15). Without a grant, the
   * user's agents and runs there use their own subscription.
   */
  private def federated(member: Member, load: RIO[BackendClient, Unit]): HtmlElement =
    val error                                    = Var(Option.empty[String])
    val owner                                    = Var(member.organizations.headOption.getOrElse(""))
    val agents                                   = Var(true)
    val runs                                     = Var(false)
    def set(org: String, a: Boolean, r: Boolean) =
      UserEndpoint.federated((member.id, org, FederatedChange(a, r))) *> load
    def grant =
      if agents.now() || runs.now() then set(owner.now(), agents.now(), runs.now())
      else ZIO.succeed(error.set(Some("Their agents, the runs their labels start, or both?")))
    div(
      cls := "user-federated",
      h3("The organization's Claude and Gemini access"),
      if member.federated.isEmpty then
        p(cls := "request-when", "None: their agents and runs use their own subscription or key.")
      else
        ul(
          member.federated.map(f =>
            li(
              span(
                strong(f.owner),
                ": ",
                List(Option.when(f.agents)("agents"), Option.when(f.runs)("runs")).flatten.mkString(" and ")
              ),
              ActionButton(set(f.owner, false, false), error.writer)(
                cls        := "scene-button secondary",
                aria.label := s"Take back ${member.github}'s access in ${f.owner}",
                "Take back"
              )
            )
          )
        )
      ,
      if member.organizations.isEmpty then
        p(cls := "request-when", "It's granted in an organization they work in: grant that first.")
      else
        Forms.asking("Grant it in an organization", error.writer)(
          Forms.field("GitHub organization", Forms.choice(member.organizations.map(o => o -> o), owner)),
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
        )(ActionButton(grant, error.writer)(cls := "scene-button", s"Grant ${member.github}"))
      ,
      ActionButton.errorText(error.signal)
    )

  private def tone(state: String): String =
    state match
      case "active"    => "good"
      case "suspended" => "bad"
      case _           => "busy"
