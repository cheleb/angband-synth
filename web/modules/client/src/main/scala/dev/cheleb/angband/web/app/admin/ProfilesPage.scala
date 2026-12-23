package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agentprofile.*
import dev.cheleb.angband.web.agentprofile.Status as ProfileStatus
import dev.cheleb.angband.web.app.Forms.field
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.AgentProfileEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * The profiles agents start with, for the admins (step 12c): saved here first,
 * then applied in the cluster. A profile chooses within the cluster's boundary,
 * never widens it: its hosts among the providers', its secrets among the
 * catalog's. angband-api decides, at each call.
 */
object ProfilesPage:

  def apply(): HtmlElement =
    div(
      cls := "requests-page profiles-page",
      h1("Profiles"),
      AdminNav(Pages.agentProfiles),
      child <-- Session.state.map {
        case Session.State.Checking                              => p("Asking the server who you are")
        case Session.State.Unreachable                           => p("Angband doesn't answer: try again later.")
        case Session.State.Known(Some(account)) if account.admin => profiles()
        case _                                                   => p("This page is for Angband's admins.")
      }
    )

  private def profiles(): HtmlElement =
    val found    = Var(Option.empty[List[AgentProfile]])
    val boundary = Var(Boundary(Nil, None))
    val error    = Var(Option.empty[String])
    val adding   = Var(false)
    val reload   = AgentProfileEndpoint.list(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ =>
        (AgentProfileEndpoint.boundary(()).map(boundary.set) *> reload)
          .catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure)))))
          .run
      ),
      p(
        cls := "agent-facts",
        "A profile is what an agent started with it may use and reach. Saving one here changes nothing in the cluster: ",
        em("Apply"),
        " does, and agents already running keep the grant they were given."
      ),
      ActionButton.errorText(error.signal),
      child <-- adding.signal.map(
        if _ then newForm(boundary.signal, reload, () => adding.set(false))
        else
          div(
            cls := "request-actions repository-add",
            button(typ := "button", cls := "scene-button", "Add a profile", onClick.mapTo(true) --> adding.writer)
          )
      ),
      child.maybe <-- found.signal.map {
        case None      => Some(p("Asking for the profiles"))
        case Some(Nil) => Some(p("There is none yet."))
        case _         => None
      },
      ul(
        children <-- found.signal
          .map(_.getOrElse(Nil))
          .split(_.name)((_, _, one) => li(child <-- one.distinct.map(item(_, boundary.signal, reload))))
      )
    )

  private def newForm(boundary: Signal[Boundary], reload: RIO[BackendClient, Unit], close: () => Unit): HtmlElement =
    val name = Var("")
    div(
      cls := "agent-sheet repository-new",
      form(
        ProfileSettings.empty,
        boundary,
        "Save",
        s => AgentProfileEndpoint.save(NewAgentProfile(name.now(), s)) *> ZIO.succeed(close()) *> reload,
        close
      )(
        field(
          "Name",
          input(
            cls         := "scene-field",
            placeholder := "sbt",
            maxLength   := 63,
            controlled(value <-- name.signal, onInput.mapToValue --> name.writer)
          ),
          small(
            "What ",
            code("angband up --profile"),
            " and the start form name it: lower-case letters, digits and dashes."
          )
        )
      )
    )

  private def item(profile: AgentProfile, boundary: Signal[Boundary], reload: RIO[BackendClient, Unit]): HtmlElement =
    val editing = Var(false)
    val error   = Var(Option.empty[String])
    div(
      cls := "user-item profile-item",
      div(cls := "agent-head", h2(profile.name), chip(profile.status)),
      child <-- editing.signal.map {
        case true =>
          form(
            profile.saved.map(_.settings).orElse(profile.applied.map(_.settings)).getOrElse(ProfileSettings.empty),
            boundary,
            "Save",
            s => AgentProfileEndpoint.change((profile.name, s)) *> ZIO.succeed(editing.set(false)) *> reload,
            () => editing.set(false)
          )()
        case false =>
          div(
            facts(profile),
            ActionButton.errorText(error.signal),
            actions(profile, editing, error, reload)
          )
      }
    )

  private def chip(status: ProfileStatus): HtmlElement =
    status match
      case ProfileStatus.Saved         => UserPages.chip("", "saved, not applied")
      case ProfileStatus.Applied       => UserPages.chip("good", "applied")
      case ProfileStatus.Changed       => UserPages.chip("busy", "changed since applied")
      case ProfileStatus.Configuration => UserPages.chip("", "Angband's configuration")
      case ProfileStatus.Unsaved       => UserPages.chip("busy", "applied, not saved here")

  private def facts(profile: AgentProfile): HtmlElement =
    // The configuration's is what runs: a declaration saved under its name waits.
    val shown =
      if profile.status == ProfileStatus.Configuration then profile.applied.map(_.settings)
      else profile.saved.map(_.settings).orElse(profile.applied.map(_.settings))
    dl(
      cls := "agent-facts profile-facts",
      shown.toList.flatMap(s =>
        List(
          UserPages.field("Hosts", span(s.hosts.mkString(", "))),
          UserPages.field("Secrets", span(if s.secrets.isEmpty then "none" else s.secrets.mkString(", "))),
          UserPages.field(
            "Narrowed to the repository",
            span(if s.repositoryScoped.isEmpty then "none" else s.repositoryScoped.mkString(", "))
          ),
          UserPages.field("Image", span(s.image.getOrElse("the cluster's default"))),
          UserPages.field("Workspace", span(s.workspaceSize.getOrElse("the cluster's default"))),
          UserPages.field(
            "Variables",
            span(if s.env.isEmpty then "none" else s.env.map(e => s"${e.name}=${e.placeholder}").mkString(", "))
          ),
          UserPages.field("Triggers", span(if s.triggers then "may use it" else "may not use it"))
        )
      ),
      profile.saved.toList.map(s => UserPages.field("Saved by", span(s.savedBy))),
      profile.applied.flatMap(_.declaredBy).toList.map(by => UserPages.field("Applied by", span(by)))
    )

  private def actions(
    profile: AgentProfile,
    editing: Var[Boolean],
    error: Var[Option[String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    val name    = profile.name
    def applyIt = AgentProfileEndpoint.applyIt(name) *> reload
    def remove  = AgentProfileEndpoint.remove(name) *> reload
    def forget  = AgentProfileEndpoint.forget(name) *> reload
    val change  =
      button(typ := "button", cls := "scene-button secondary", "Change", onClick.mapTo(true) --> editing.writer)
    val removing = Forms.asking("Remove from the cluster", error.writer)(
      p(
        "The start form and triggers no longer offer ",
        strong(name),
        ". Agents running with it keep their grant until it ends. What is saved here stays."
      )
    )(ActionButton(remove, error.writer)(cls := "scene-button", s"Remove $name"))
    profile.status match
      case ProfileStatus.Configuration if profile.saved.isDefined =>
        div(
          p(
            cls := "request-when",
            "It comes from Angband's configuration. A declaration is saved under its name: once the configuration ",
            "lets it go, ",
            em("Apply"),
            " makes it again, from here."
          ),
          div(
            cls := "request-actions",
            ActionButton(applyIt, error.writer)(cls := "scene-button", "Apply"),
            change,
            Forms.asking("Forget", error.writer)(
              p("What is saved for ", strong(name), " goes. The configuration's stays.")
            )(ActionButton(forget, error.writer)(cls := "scene-button", s"Forget $name"))
          )
        )
      case ProfileStatus.Configuration =>
        p(
          cls := "request-when",
          "It comes from Angband's configuration: it's changed there. To move it here, add a profile of the same ",
          "name: it's saved, and applied once the configuration lets it go."
        )
      case ProfileStatus.Saved =>
        div(
          cls := "request-actions",
          ActionButton(applyIt, error.writer)(cls := "scene-button", "Apply"),
          change,
          Forms.asking("Forget", error.writer)(
            p("What is saved for ", strong(name), " goes. Nothing is in the cluster.")
          )(
            ActionButton(forget, error.writer)(cls := "scene-button", s"Forget $name")
          )
        )
      case ProfileStatus.Applied =>
        div(cls := "request-actions", change, removing)
      case ProfileStatus.Changed =>
        div(
          cls := "request-actions",
          ActionButton(applyIt, error.writer)(cls := "scene-button", "Apply again"),
          change,
          removing
        )
      case ProfileStatus.Unsaved =>
        div(cls := "request-actions", removing)

  /**
   * The settings, to write or change. Hosts and secrets are picked from the
   * boundary; one saved before that isn't in it any more stays shown, so that
   * angband-api says why.
   */
  private def form(
    initial: ProfileSettings,
    boundary: Signal[Boundary],
    submit: String,
    save: ProfileSettings => RIO[BackendClient, Unit],
    cancel: () => Unit
  )(first: Modifier[HtmlElement]*): HtmlElement =
    val hosts                                                = Var(initial.hosts.toSet)
    val secrets                                              = Var(initial.secrets.toSet)
    val scoped                                               = Var(initial.repositoryScoped.toSet)
    val typed                                                = Var(initial.secrets.mkString(", "))
    val image                                                = Var(initial.image.getOrElse(""))
    val workspace                                            = Var(initial.workspaceSize.getOrElse(""))
    val env                                                  = Var(initial.env.map(e => s"${e.name}=${e.placeholder}").mkString("\n"))
    val triggers                                             = Var(initial.triggers)
    val error                                                = Var(Option.empty[String])
    def wanted(known: Option[List[String]]): ProfileSettings =
      val chosen =
        known.fold(typed.now().split("[,\\s]+").map(_.trim).filter(_.nonEmpty).toList)(_ => secrets.now().toList.sorted)
      ProfileSettings(
        Option(image.now().trim).filter(_.nonEmpty),
        chosen,
        scoped.now().filter(chosen.contains).toList.sorted,
        hosts.now().toList.sorted,
        env.now().linesIterator.map(_.trim).filter(_.nonEmpty).toList.map { line =>
          val (k, v) = line.span(_ != '=')
          EnvVar(k.trim, v.drop(1).trim)
        },
        Option(workspace.now().trim).filter(_.nonEmpty),
        triggers.now()
      )
    val known = boundary.map(_.secrets)
    div(
      cls := "repository-form profile-form",
      first,
      field("Hosts it may reach", checks(boundary.map(_.hosts), hosts), small("The providers': the chart's list.")),
      field(
        "Secrets its grant holds",
        div(child <-- known.map {
          case Some(all) => checks(Val(all), secrets)
          case None      =>
            input(
              cls         := "scene-field",
              placeholder := "GITHUB_APP_RW, MAVEN",
              controlled(value <-- typed.signal, onInput.mapToValue --> typed.writer)
            )
        }),
        small("The catalog's, by name: never a value.")
      ),
      field(
        "Narrowed to the agent's repository",
        checks(
          known
            .combineWith(secrets.signal, typed.signal)
            .map((all, picked, text) =>
              all.fold(text.split("[,\\s]+").map(_.trim).filter(_.nonEmpty).toList)(_ => picked.toList.sorted)
            ),
          scoped
        )
      ),
      field(
        "Variables, one NAME=ANGBAND_PH_… on each line",
        textArea(
          cls         := "scene-field",
          rows        := 3,
          placeholder := "GH_TOKEN=ANGBAND_PH_GITHUB_APP_RW",
          controlled(value <-- env.signal, onInput.mapToValue --> env.writer)
        ),
        small("A placeholder only: the gateway puts the secret in, on the way out.")
      ),
      field(
        "Image",
        input(
          cls         := "scene-field",
          placeholder := "the cluster's default",
          controlled(value <-- image.signal, onInput.mapToValue --> image.writer)
        )
      ),
      field(
        "Workspace size",
        input(
          cls         := "scene-field",
          placeholder := "the cluster's default, such as 10Gi",
          controlled(value <-- workspace.signal, onInput.mapToValue --> workspace.writer)
        ),
        small("For agents created after: a workspace's size can't change.")
      ),
      label(
        cls := "repository-field profile-check",
        input(typ := "checkbox", checked <-- triggers.signal, onInput.mapToChecked --> triggers.writer),
        span("Triggers may use it: their runs then may hold its secrets and image. Never a person's secret.")
      ),
      ActionButton.errorText(error.signal),
      div(
        cls := "request-actions",
        child <-- known.map(k => ActionButton(save(wanted(k)), error.writer)(cls := "scene-button", submit)),
        button(typ := "button", cls := "scene-button secondary", "Cancel", onClick --> (_ => cancel()))
      )
    )

  /**
   * A checkbox for each of `all`, and for each chosen that isn't among them.
   */
  private def checks(all: Signal[List[String]], chosen: Var[Set[String]]): HtmlElement =
    div(
      cls := "profile-checks",
      children <-- all
        .combineWith(chosen.signal)
        .map((names, now) => (names ++ now.diff(names.toSet).toList.sorted).distinct)
        .distinct
        .split(identity)((name, _, _) =>
          label(
            cls := "profile-check",
            input(
              typ := "checkbox",
              checked <-- chosen.signal.map(_.contains(name)),
              onInput.mapToChecked --> (on => chosen.update(s => if on then s + name else s - name))
            ),
            span(name)
          )
        )
    )
