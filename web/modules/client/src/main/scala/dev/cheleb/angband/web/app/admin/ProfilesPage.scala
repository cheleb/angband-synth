package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agentimage.{AgentImage, AgentImages}
import dev.cheleb.angband.web.agentprofile.*
import dev.cheleb.angband.web.agentprofile.Status as ProfileStatus
import dev.cheleb.angband.web.app.Forms.field
import dev.cheleb.angband.web.app.{ActionButton, Forms, HarnessLogo, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.{AgentImageEndpoint, AgentProfileEndpoint}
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
    // None: they couldn't be read, or not yet. Any name may be written then, and angband-api answers.
    val images = Var(Option.empty[AgentImages])
    val error  = Var(Option.empty[String])
    val adding = Var(false)
    val reload = AgentProfileEndpoint.list(()).map(all => found.set(Some(all)))
    div(
      onMountCallback(_ =>
        (AgentProfileEndpoint.boundary(()).map(boundary.set) *> reload)
          .catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure)))))
          .run
      ),
      onMountCallback(_ => AgentImageEndpoint.list(()).map(l => images.set(Some(l))).ignore.run),
      p(
        cls := "agent-facts",
        "A profile is what an agent started with it may use and reach. Saving one here changes nothing in the cluster: ",
        em("Apply"),
        " does, and nothing waits here any more. Agents already running keep the grant they were given."
      ),
      ActionButton.errorText(error.signal),
      child <-- adding.signal.map(
        if _ then newForm(boundary.signal, images.signal, reload, () => adding.set(false))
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
          .split(_.name)((_, _, one) => li(child <-- one.distinct.map(item(_, boundary.signal, images.signal, reload))))
      )
    )

  private def newForm(
    boundary: Signal[Boundary],
    images: Signal[Option[AgentImages]],
    reload: RIO[BackendClient, Unit],
    close: () => Unit
  ): HtmlElement =
    val name = Var("")
    div(
      cls := "agent-sheet repository-new",
      form(
        ProfileSettings.empty,
        boundary,
        images,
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

  private def item(
    profile: AgentProfile,
    boundary: Signal[Boundary],
    images: Signal[Option[AgentImages]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    val editing = Var(false)
    val error   = Var(Option.empty[String])
    div(
      cls := "user-item profile-item",
      div(
        cls := "agent-head",
        child.maybe <-- boundary.map(b => harnessOf(profile, b)).distinct.map(_.flatMap(HarnessLogo(_))),
        h2(profile.name),
        chip(profile.status)
      ),
      child <-- editing.signal.map {
        case true =>
          form(
            profile.saved.map(_.settings).orElse(profile.applied.map(_.settings)).getOrElse(ProfileSettings.empty),
            boundary,
            images,
            "Save",
            s => save(profile, s) *> ZIO.succeed(editing.set(false)) *> reload,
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

  /**
   * What its agents run now; or will, when it's only saved.
   */
  private def harnessOf(profile: AgentProfile, boundary: Boundary): Option[String] =
    profile.applied
      .flatMap(a => a.harness.orElse(a.settings.harness))
      .orElse(profile.saved.filter(_ => profile.applied.isEmpty).flatMap(_.settings.harness))
      .orElse(boundary.harnesses.flatMap(_.find(_.default)).map(_.name))

  /**
   * Changes to what is applied are begun with the first save. The
   * configuration's isn't what they change: they wait for it to go.
   */
  private def save(profile: AgentProfile, settings: ProfileSettings): RIO[BackendClient, Unit] =
    if profile.saved.isDefined then AgentProfileEndpoint.change((profile.name, settings))
    else AgentProfileEndpoint.save(NewAgentProfile(profile.name, settings, profile.applied.map(_.settings)))

  private def chip(status: ProfileStatus): HtmlElement =
    status match
      case ProfileStatus.Saved         => UserPages.chip("", "saved, not applied")
      case ProfileStatus.Applied       => UserPages.chip("good", "applied")
      case ProfileStatus.Changed       => UserPages.chip("busy", "changes waiting")
      case ProfileStatus.Configuration => UserPages.chip("", "Angband's configuration")

  private def facts(profile: AgentProfile): HtmlElement =
    // The configuration's is what runs: a declaration saved under its name waits.
    val waiting = profile.saved.filterNot(_ => profile.status == ProfileStatus.Configuration)
    val both    = waiting.isDefined && profile.applied.isDefined
    div(
      Option.when(profile.stale)(
        p(
          cls := "bad-text",
          "What is applied changed since these changes began, or wasn't known then: look at both before you apply yours."
        )
      ),
      profile.applied.map(a =>
        settings(
          Option.when(both)("What is applied"),
          a.settings,
          a.harness.fold("the cluster's default")(h => s"$h (the cluster's default)"),
          s"${a.image} (the cluster's default)",
          s"${a.workspaceSize} (the cluster's default)",
          a.declaredBy.map(by => UserPages.field("Applied by", span(by)))
        )
      ),
      waiting.map(s =>
        settings(
          Option.when(both)("What waits"),
          s.settings,
          "the cluster's default",
          "the harness's, or the cluster's default",
          "the cluster's default",
          Some(UserPages.field("Saved by", span(s.savedBy)))
        )
      )
    )

  private def settings(
    title: Option[String],
    s: ProfileSettings,
    defaultHarness: String,
    defaultImage: String,
    defaultSize: String,
    by: Option[Modifier[HtmlElement]]
  ): HtmlElement =
    div(
      cls := "repository-settings",
      title.map(h3(_)),
      dl(
        cls := "agent-facts profile-facts",
        UserPages.field("Harness", span(s.harness.getOrElse(defaultHarness))),
        UserPages.field("Hosts", span(s.hosts.mkString(", "))),
        UserPages.field("Secrets", span(if s.secrets.isEmpty then "none" else s.secrets.mkString(", "))),
        UserPages.field(
          "Narrowed to the repository",
          span(if s.repositoryScoped.isEmpty then "none" else s.repositoryScoped.mkString(", "))
        ),
        UserPages.field("Image", span(s.image.getOrElse(defaultImage))),
        UserPages.field("Workspace", span(s.workspaceSize.getOrElse(defaultSize))),
        UserPages.field(
          "Variables",
          span(if s.env.isEmpty then "none" else s.env.map(e => s"${e.name}=${e.placeholder}").mkString(", "))
        ),
        UserPages.field("Triggers", span(if s.triggers then "may use it" else "may not use it")),
        by
      )
    )

  private def actions(
    profile: AgentProfile,
    editing: Var[Boolean],
    error: Var[Option[String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    val name = profile.name
    // A refusal may come from a page out of date: read again after it too.
    def applying(seen: Option[ProfileSettings]) =
      AgentProfileEndpoint.applyIt((name, seen)).tapError(_ => reload.ignore) *> reload
    def applyIt = applying(None)
    def remove  = AgentProfileEndpoint.remove(name) *> reload
    def forget  = AgentProfileEndpoint.forget(name) *> reload
    val change  =
      button(typ := "button", cls := "scene-button secondary", "Change", onClick.mapTo(true) --> editing.writer)
    val removing = Forms.asking("Remove from the cluster", error.writer)(
      p(
        "The start form and triggers no longer offer ",
        strong(name),
        ". Agents running with it keep their grant until it ends. ",
        if profile.saved.isDefined then
          "The changes that wait stay here, to apply later. What is applied now isn't kept."
        else "Its settings are saved here, to apply again later."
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
        div(
          cls := "request-actions",
          // An angband-api too old to say what it leaves to the cluster: a copy would keep today's defaults.
          Option.when(profile.applied.exists(_.exact))(change),
          removing
        )
      case ProfileStatus.Changed =>
        div(
          cls := "request-actions",
          if profile.stale then
            Forms.asking("Apply", error.writer)(
              p("What is applied now is replaced with what waits, and isn't kept.")
            )(
              ActionButton(applying(profile.applied.map(_.settings)), error.writer)(
                cls := "scene-button",
                "Replace what is applied"
              )
            )
          else ActionButton(applyIt, error.writer)(cls := "scene-button", "Apply"),
          change,
          removing,
          ActionButton(forget, error.writer)(cls := "scene-button secondary", "Discard the changes")
        )

  /**
   * The settings, to write or change. Hosts and secrets are picked from the
   * boundary; one saved before that isn't in it any more stays shown, so that
   * angband-api says why.
   */
  private def form(
    initial: ProfileSettings,
    boundary: Signal[Boundary],
    images: Signal[Option[AgentImages]],
    submit: String,
    save: ProfileSettings => RIO[BackendClient, Unit],
    cancel: () => Unit
  )(first: Modifier[HtmlElement]*): HtmlElement =
    val hosts                                                = Var(initial.hosts.toSet)
    val secrets                                              = Var(initial.secrets.toSet)
    val scoped                                               = Var(initial.repositoryScoped.toSet)
    val typed                                                = Var(initial.secrets.mkString(", "))
    val harness                                              = Var(initial.harness.getOrElse(""))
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
        triggers.now(),
        Option(harness.now()).filter(_.nonEmpty)
      )
    val known = boundary.map(_.secrets)
    div(
      cls := "repository-form profile-form",
      first,
      child.maybe <-- boundary.map(_.harnesses).distinct.map(_.map(harnesses(_, harness))),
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
      child <-- images
        .combineWith(
          harness.signal
            .combineWith(boundary.map(_.harnesses))
            .map((h, all) => Option(h).filter(_.nonEmpty).orElse(all.flatMap(_.find(_.default)).map(_.name)))
        )
        .distinct
        .map((list, of) => imageField(list.zip(of), image)),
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
   * The default one is chosen by naming none: the profile follows the
   * cluster's. One saved before that the cluster no longer has stays shown, so
   * that angband-api says why.
   */
  private def harnesses(all: List[Harness], chosen: Var[String]): HtmlElement =
    val default = all.filter(_.default)
    val listed  = default.map(h => "" -> s"${h.name} (the cluster's default)") ++ all.map(h => h.name -> h.name)
    val gone    = List(chosen.now()).filter(now => !listed.exists(_._1 == now)).map(h => h -> h)
    field(
      "Harness",
      Forms.choice(listed ++ gone, chosen),
      child <-- chosen.signal.map(now =>
        small(
          (if now.isEmpty then default else all.filter(_.name == now)).headOption.fold(
            "Angband's configuration no longer has it."
          )(h =>
            val uses =
              if h.credentials.isEmpty then "no credential" else s"credentials for ${h.credentials.mkString(", ")} only"
            s"The coding agent the image runs. Its agents get $uses."
          )
        )
      )
    )

  /**
   * The listed images that have the harness, to choose from; any may be written
   * where agents aren't held to the list, or while it isn't known. One set
   * before that doesn't fit stays shown, with why, for the admin to change.
   */
  private def imageField(known: Option[(AgentImages, String)], chosen: Var[String]): HtmlElement =
    val default = "the harness's, or the cluster's default"
    val refusal = chosen.signal.map(now =>
      for
        (list, harness) <- known
        image           <- Option(now.trim).filter(_.nonEmpty)
        why             <- list.refusal(image, harness)
      yield why
    )
    val written = (offered: List[String]) =>
      val offeredId = "agent-images-offered"
      div(
        input(
          cls         := "scene-field",
          placeholder := default,
          listId      := offeredId,
          controlled(value <-- chosen.signal, onInput.mapToValue --> chosen.writer)
        ),
        dataList(idAttr := offeredId, offered.map(o => option(value := o)))
      )
    known match
      case Some((list, harness)) =>
        // As it was written: another spelling of the same image isn't a change.
        val now     = chosen.now()
        val offered = list.choices(harness).map(_.image)
        val kept    = Option(now).filter(_.nonEmpty).toList
        val others  = offered.filterNot(o => kept.exists(k => AgentImage.fullName(k) == o))
        field(
          "Image",
          if list.enforced then Forms.choice(("" -> default) :: (kept ++ others).map(i => i -> i), chosen)
          else written(offered),
          child <-- refusal.map {
            case Some(why) =>
              small(
                cls := "bad-text",
                if list.enforced then s"No agent would start on it: $why." else s"Agents may still use it, but $why."
              )
            case None => small(s"Those listed in Images that have the harness $harness.")
          }
        )
      case None => field("Image", written(Nil))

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
