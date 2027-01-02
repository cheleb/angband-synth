package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, GitHubReturn, UserPages}
import dev.cheleb.angband.web.http.endpoints.{OrganizationEndpoint, OrganizationRequestEndpoint, UserEndpoint}
import dev.cheleb.angband.web.organizationrequest.Onboarder
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import frontroute.BrowserNavigation
import zio.*

/**
 * One GitHub organization, for the admins (plans/admin-ui.md): its state, where
 * its Claude and Gemini access comes from (an Anthropic organization, step 16c;
 * a Google Cloud project, step 18e), who works there, and removing one
 * onboarded here. It's also where GitHub sends the browser back while one is
 * onboarded (step 14e). angband-api decides who may, at each call.
 */
object OrganizationPage:

  def apply(owner: String): HtmlElement =
    OrganizationsPage.page(owner, Pages.organizations)(content(owner))

  private def content(owner: String): HtmlElement =
    val back                                                         = GitHubReturn(owner, s"/${Pages.organizations}/$owner") // GitHub's redirects come first
    val found                                                        = Var(Option.empty[Option[GitHubOrganization]])          // None until asked
    val to                                                           = Var(LinkedTo())
    val status                                                       = Var(Option.empty[String])
    val error                                                        = Var(Option.empty[String])
    def tell(failure: Throwable)                                     = ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))
    val organization: RIO[BackendClient, Option[GitHubOrganization]] =
      OrganizationEndpoint.list(()).map { all =>
        val one = all.find(_.owner.equalsIgnoreCase(owner))
        found.set(Some(one))
        one
      }
    // angband-authz checks an installation within seconds: its state until then.
    def watch(left: Int): RIO[BackendClient, Unit] =
      organization.flatMap {
        case Some(o) if o.state == "checking" && left > 0 => watch(left - 1).delay(2.seconds)
        case _                                            => ZIO.unit
      }
    val users: RIO[BackendClient, Unit]   = UserEndpoint.list(()).map(l => to.update(_.copy(users = Some(l))))
    val choices: RIO[BackendClient, Unit] =
      OrganizationEndpoint.anthropicOrganizations(()).map(l => to.update(_.copy(anthropic = l))) *>
        OrganizationEndpoint.googleProjects(()).map(l => to.update(_.copy(google = l)))
    val load = organization.unit
    div(
      onMountCallback(_ =>
        (back.carryOn(status.writer) *> watch(30) *> ZIO.succeed(if back.installed then status.set(None)))
          .catchAll(failure => ZIO.succeed(status.set(None)) *> tell(failure) *> load.catchAll(tell))
          .run
      ),
      onMountCallback(_ => users.catchAll(tell).run),
      onMountCallback(_ => choices.catchAll(tell).run),
      p(a(href := s"/${Pages.organizations}", "All the organizations")),
      child.maybe <-- status.signal.map(_.map(p(_))),
      ActionButton.errorText(error.signal),
      child <-- found.signal.distinct.map {
        case None          => p(s"Asking for $owner")
        case Some(None)    => unknown(owner)
        case Some(Some(o)) =>
          div(
            facts(o, load, error.writer),
            if OrganizationsPage.accepted(o) then onboarder(o, to.signal, load) else access(o, to.signal, load)
          )
      },
      child.maybe <-- found.signal
        .map(_.flatten)
        .distinct
        .combineWith(to.signal.map(_.users).distinct)
        .map((o, all) => o.map(people(_, all, users)))
    )

  /**
   * Removed, or never here. Its App's key may still be in the store, which
   * would stop its next onboarding.
   */
  private def unknown(owner: String): HtmlElement =
    val error   = Var(Option.empty[String])
    val deleted = Var(false)
    div(
      cls := "admin-card",
      p(s"Angband doesn't know $owner."),
      child <-- deleted.signal.map {
        case true  => p("The key of its App is deleted.")
        case false =>
          Forms.asking("Delete its App's key", error.writer)(
            p(
              "If the secret store still has the key of ",
              strong(owner),
              "'s App, it goes for good. Needed before onboarding it again."
            )
          )(
            ActionButton(OrganizationEndpoint.deleteKey(owner) *> ZIO.succeed(deleted.set(true)), error.writer)(
              cls := "scene-button",
              "Delete the key"
            )
          )
      },
      ActionButton.errorText(error.signal)
    )

  /**
   * `failed` is the page's own error: it stays when the organization is gone
   * and its key isn't.
   */
  private def facts(
    o: GitHubOrganization,
    load: RIO[BackendClient, Unit],
    failed: Observer[Option[String]]
  ): HtmlElement =
    val error     = Var(Option.empty[String])
    val withKey   = Var(true)
    val hasKey    = !OrganizationsPage.accepted(o)
    def deleteKey =
      OrganizationEndpoint
        .deleteKey(o.owner)
        .as(true)
        .catchAll(failure =>
          ZIO.succeed(
            failed.onNext(Some(s"${o.owner} is removed, but not its App's key: ${ActionButton.messageOf(failure)}"))
          ) *> load.as(false)
        )
    div(
      cls := "admin-card",
      div(
        cls := "agent-head",
        UserPages.chip(OrganizationsPage.tone(o.state), o.state),
        if o.managed then UserPages.chip("", "onboarded here") else UserPages.chip("", "configured"),
        UserPages.outside(s"https://github.com/${o.owner}", "on GitHub")
      ),
      o.detail.map(d => p(cls := "request-when", d)),
      p(
        cls := "request-when",
        List(o.app.map(a => s"App $a"), o.installationId.map(i => s"installation $i")).flatten.mkString(", ")
      ),
      o.installUrl.map(u => p(UserPages.outside(u, "Install its App on GitHub"), ", then GitHub sends you back here.")),
      ActionButton.errorText(error.signal),
      Option.when(o.managed)(
        Forms.asking("Remove", error.writer)(
          p(
            strong(o.owner),
            if OrganizationsPage.accepted(o) then
              ": whoever was accepted to onboard it can't any more, and isn't granted it any more."
            else
              span(
                ": its agents and runs lose GitHub at once. The App stays on GitHub, for the organization's owners to delete."
              )
          ),
          Option.when(hasKey)(
            label(
              cls := "repository-field profile-check",
              input(typ := "checkbox", checked <-- withKey.signal, onInput.mapToChecked --> withKey.writer),
              span("Delete its App's key from the secret store too, for good")
            )
          )
        )(
          ActionButton(
            OrganizationEndpoint.remove(o.owner) *>
              ZIO
                .suspendSucceed(if hasKey && withKey.now() then deleteKey else ZIO.succeed(true))
                .map(done => if done then BrowserNavigation.pushState(url = s"/${Pages.organizations}")),
            error.writer
          )(cls := "scene-button", s"Remove ${o.owner}")
        )
      )
    )

  /**
   * An approval (plans/organization-requests.md): who has to make its App, and
   * another hour for them once it's over.
   */
  private def onboarder(o: GitHubOrganization, to: Signal[LinkedTo], load: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    val who   = to.map(_.users.flatMap(_.find(m => o.onboarder.contains(m.id))).fold("its onboarder")(_.github))
    div(
      cls := "admin-card",
      h2("Waiting for its App"),
      p(
        child.text <-- who.map(name =>
          if o.state == "expired" then s"$name was accepted to make Angband's App there, and didn't in time."
          else s"$name was accepted, and has an hour to make Angband's App there."
        )
      ),
      Option
        .when(o.state == "expired")(o.onboarder)
        .flatten
        .map(id =>
          ActionButton(OrganizationRequestEndpoint.acceptAgain((o.owner, Onboarder(id))) *> load, error.writer)(
            cls := "scene-button",
            "Accept again"
          )
        ),
      ActionButton.errorText(error.signal)
    )

  private def access(o: GitHubOrganization, to: Signal[LinkedTo], load: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "admin-card",
      h2("The organization's own access"),
      claude(o, to, load, error.writer),
      gemini(o, to, load, error.writer),
      ActionButton.errorText(error.signal)
    )

  /**
   * Who works here, each with whose Claude and Gemini access they use, and
   * letting someone in.
   */
  private def people(
    o: GitHubOrganization,
    all: Option[List[Member]],
    load: RIO[BackendClient, Unit]
  ): HtmlElement =
    val here = all.map(Member.workingIn(o.owner, _))
    div(
      cls := "admin-card grants",
      h2("Who works here"),
      here match
        case None      => p(cls := "request-when", "Asking for the users")
        case Some(Nil) => p(cls := "request-when", "Nobody yet.")
        case Some(l)   =>
          ul(
            l.map(m =>
              Grants.row(m, o.owner, load)(
                strong(m.github),
                Option.when(m.state != "active")(UserPages.chip("bad", m.state)),
                Option.when(m.you)(UserPages.chip("", "you"))
              )
            )
          )
      ,
      all.map(Member.notIn(o.owner, _)).filter(_.nonEmpty).map(letIn(o.owner, _, load))
    )

  private def letIn(owner: String, others: List[Member], load: RIO[BackendClient, Unit]): HtmlElement =
    val error  = Var(Option.empty[String])
    val chosen = Var("")
    val access = Grants.Access(Federated(owner, agents = false, runs = false))
    def grant  = others.find(_.id.toString == chosen.now()) match
      case None    => ZIO.succeed(error.set(Some("Who?")))
      case Some(m) =>
        // Two calls: what the first did shows even when the second fails.
        UserEndpoint.grant((m.id, owner)) *> ZIO.when(access.any)(access.put(m, owner)).onExit(_ => load.ignore).unit
    div(
      Forms.asking("Let someone in", error.writer)(
        Forms.field("Who", Forms.choice(("" -> "Choose one") :: others.map(m => m.id.toString -> m.github), chosen)),
        access.boxes
      )(ActionButton(grant, error.writer)(cls := "scene-button", "Let them in")),
      ActionButton.errorText(error.signal)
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
        p("Claude: ", strong("the catalog's, as said above"))
      )
    ) { l =>
      val text = "none, so only people's own subscriptions here"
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
        "none, so only people's own keys here"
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
      p(s"$what: ", strong(text)),
      Forms.opening("Change", s"Change $what")(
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
                  if who.isEmpty then s"Nobody is granted ${o.owner}'s access yet: that's below."
                  else s"Already granted ${o.owner}'s access, so able to use $c at once: ${who.mkString(", ")}."
                ),
                ActionButton(put(Some(c)), error)(cls := "scene-button", s"Link ${o.owner} to $c")
              )
          }
        )
      )
    )
