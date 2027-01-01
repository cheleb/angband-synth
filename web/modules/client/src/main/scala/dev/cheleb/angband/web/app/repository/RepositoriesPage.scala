package dev.cheleb.angband.web.app.repository

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.app.{ActionButton, Forms, HarnessLogo, RepositoryField, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.{AgentEndpoint, RepositoryEndpoint}
import dev.cheleb.angband.web.onboarding.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * The repositories whose labels start runs: saved first, then up or down.
 */
object RepositoriesPage:

  def apply(): HtmlElement =
    div(
      cls := "agents-page repositories-page",
      h1(child.text <-- Session.account.map(a => if a.exists(_.admin) then "Repositories" else "Your repositories")),
      child <-- UserPages.forUsers(repositories())
    )

  private def repositories(): HtmlElement =
    val found    = Var(Option.empty[List[Repository]])
    val error    = Var(Option.empty[String])
    val profiles = Var(List.empty[String])
    // By profile. Without them, no logo.
    val harnesses = Var(Map.empty[String, String])
    val adding    = Var(false)
    val list      = RepositoryEndpoint.list(())
    val reload    = list.map(all => found.set(Some(all)))
    div(
      // Without their names, a form still shows those chosen before.
      onMountCallback(_ => RepositoryEndpoint.profiles(()).map(profiles.set).ignore.run),
      onMountCallback(_ =>
        AgentEndpoint
          .choices(())
          .map(c => harnesses.set(c.profiles.flatMap(p => p.harness.map(p.name -> _)).toMap))
          .ignore
          .run
      ),
      UserPages.readAgain(list, found.writer.contramapSome, error.writer),
      p(
        cls := "agent-facts",
        "Once a repository is up, putting one of its labels on an issue, on GitHub, starts a run. ",
        "Saving one here, or changes to one that is up, starts nothing. In an organization Angband isn't in yet? ",
        a(href := s"/${Pages.onboardings}", "Ask for it"),
        "."
      ),
      ActionButton.errorText(error.signal),
      child <-- adding.signal.map(if _ then form(profiles.signal, reload, () => adding.set(false))
      else addButton(adding)),
      child.maybe <-- found.signal
        .combineWith(error.signal)
        .map {
          case (None, None)      => Some(p("Asking for the repositories"))
          case (Some(Nil), None) => Some(p("There is none yet."))
          case _                 => None
        },
      ul(
        children <-- found.signal
          .map(_.getOrElse(Nil))
          .split(key)((_, _, one) => item(one, profiles.signal, harnesses.signal, reload))
      )
    )

  /**
   * One for each person's: the same while what they saved comes and goes.
   */
  private def key(r: Repository): String =
    s"${r.repository.toLowerCase} ${r.saved.map(_.addedBy).orElse(r.up.flatMap(_.declaredBy)).getOrElse("")}"

  private def addButton(adding: Var[Boolean]): HtmlElement =
    div(
      cls := "request-actions repository-add",
      button(typ := "button", cls := "scene-button", "Add a repository", onClick.mapTo(true) --> adding.writer)
    )

  private def form(
    profiles: Signal[List[String]],
    reload: RIO[BackendClient, Unit],
    close: () => Unit
  ): HtmlElement =
    val name = Var("")
    div(
      cls := "agent-sheet repository-new",
      SettingsForm(
        Settings(None, List(Trigger("", Nil, None, RunAs.labeller))),
        profiles,
        "Save",
        settings => RepositoryEndpoint.add(NewRepository(name.now(), settings)) *> ZIO.succeed(close()) *> reload,
        close
      )(
        RepositoryField(
          name,
          "You must be its admin on GitHub, and Angband's GitHub App must have access to it. That's checked again when it goes up."
        )
      )
    )

  private def item(
    repository: Signal[Repository],
    profiles: Signal[List[String]],
    harnesses: Signal[Map[String, String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    // As it was when they pressed Change: a list read again meanwhile must not take away what they write.
    val editing = Var(Option.empty[Repository])
    val error   = Var(Option.empty[String])
    li(
      child <-- editing.signal.flatMapSwitch {
        case Some(r) => Val(edit(r, profiles, harnesses, reload, () => editing.set(None)))
        // Only when it changed: nor the button being pressed.
        case None => repository.distinct.map(show(_, harnesses, editing, error, reload))
      },
      ActionButton.errorText(error.signal)
    )

  /**
   * With the harnesses its triggers' runs have: what runs, else what waits.
   */
  private def head(r: Repository, harnesses: Signal[Map[String, String]]): HtmlElement =
    val profiles = r.up.map(_.settings).orElse(r.saved.map(_.settings)).toList.flatMap(RepositoryParts.profiles)
    div(
      cls := "agent-head",
      children <-- harnesses.map(of => HarnessLogo.all(profiles.flatMap(of.get))).distinct,
      h2(UserPages.repository(r.repository)),
      RepositoryParts.chips(r)
    )

  private def show(
    r: Repository,
    harnesses: Signal[Map[String, String]],
    editing: Var[Option[Repository]],
    error: Var[Option[String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    div(
      head(r, harnesses),
      facts(r),
      r.up.flatMap(_.detail).map(p(cls := "bad-text", _)),
      r.up
        .map(_.running)
        .filter(issues => issues.nonEmpty && canGoDown(r))
        .map(RepositoryParts.waiting(r.repository, _)),
      Option.when(r.stale)(
        p(
          cls := "bad-text",
          "What runs changed since these changes began, or wasn't known then: look at both before you apply yours."
        )
      ),
      (r.saved, r.up) match
        case (Some(saved), Some(up)) if !up.settings.sameAs(saved.settings) =>
          List(
            RepositoryParts.settings(Some("What runs"), up.settings, harnesses),
            RepositoryParts.settings(Some("What waits"), saved.settings, harnesses)
          )
        case _ =>
          r.up.map(_.settings).orElse(r.saved.map(_.settings)).map(RepositoryParts.settings(None, _, harnesses)).toList
      ,
      div(cls := "request-actions", actions(r, editing, error, reload))
    )

  private def facts(r: Repository): Option[HtmlElement] =
    val saved    = r.saved.filterNot(_ => r.mine).map(s => s"saved by ${s.addedBy}")
    val declared = r.up
      .filterNot(_ => r.status == Status.Changed || (r.mine && r.status == Status.Up))
      .map(RepositoryParts.declaredBy)
    Option.when(saved.isDefined || declared.isDefined)(
      p(cls := "agent-facts", (saved ++ declared).mkString(" · ").capitalize)
    )

  /**
   * The configuration's is changed there.
   */
  private def canGoDown(r: Repository): Boolean =
    r.status == Status.Changed || (r.status == Status.Up && r.up.exists(_.declaredBy.isDefined))

  private def actions(
    r: Repository,
    editing: Var[Option[Repository]],
    error: Var[Option[String]],
    reload: RIO[BackendClient, Unit]
  ): List[HtmlElement] =
    def does(name: String, look: String, action: => RIO[BackendClient, Unit], off: Boolean = false) =
      // A refusal may come from a page out of date: read again after it too.
      val button = ActionButton(action.tapError(_ => reload.ignore) *> reload, error.writer)(
        cls        := look,
        aria.label := s"$name: ${r.repository}",
        name
      )
      if off then fixed(name) else button
    val first = "scene-button"
    val other = "scene-button secondary"
    val live  = r.up.map(_.settings)
    val ups   = r.saved.filter(_ => r.mine).toList.flatMap { saved =>
      r.status match
        case Status.Down               => List(does("Up", first, RepositoryEndpoint.up((saved.id, None))))
        case Status.Changed if r.stale =>
          List(
            Forms.asking("Apply", error.writer)(
              p("What runs now is replaced with what waits, and isn't kept.")
            )(does("Replace what runs", first, RepositoryEndpoint.up((saved.id, live))))
          )
        case Status.Changed => List(does("Apply", first, RepositoryEndpoint.up((saved.id, None))))
        case _              => Nil
    }
    val down = Option.when(canGoDown(r)) {
      val off    = r.up.exists(_.running.nonEmpty)
      def goDown = RepositoryEndpoint.down(LiveRepository(r.repository))
      if r.status == Status.Changed && !off then
        Forms.asking("Down", error.writer)(
          p("The changes that wait stay here, to put up later. What runs now isn't kept.")
        )(does("Put it down", first, goDown))
      else does("Down", other, goDown, off)
    }
    val change = Option.when(r.mine)(
      button(
        typ        := "button",
        cls        := other,
        aria.label := s"Change: ${r.repository}",
        "Change",
        onClick --> { _ =>
          error.set(None)
          editing.set(Some(r))
        }
      )
    )
    val forget = r.saved.filter(_ => r.mine || !canGoDown(r)).map { saved =>
      val name = if r.status == Status.Changed then "Discard the changes" else "Forget"
      does(name, other, RepositoryEndpoint.forget(saved.id))
    }
    // To move it here: it waits, until the configuration lets it go.
    val copy = r.up
      .filter(u => r.saved.isEmpty && u.declaredBy.isEmpty)
      .map(u => does("Save it here", first, RepositoryEndpoint.add(NewRepository(r.repository, u.settings))))
    ups ++ down ++ change ++ forget ++ copy

  private def fixed(name: String): HtmlElement =
    button(typ := "button", cls := "scene-button secondary", disabled := true, name)

  private def edit(
    r: Repository,
    profiles: Signal[List[String]],
    harnesses: Signal[Map[String, String]],
    reload: RIO[BackendClient, Unit],
    close: () => Unit
  ): HtmlElement =
    div(
      head(r, harnesses),
      SettingsForm(
        r.saved.map(_.settings).orElse(r.up.map(_.settings)).getOrElse(Settings(None, Nil)),
        profiles,
        "Save",
        settings => save(r, settings) *> reload *> ZIO.succeed(close()),
        close
      )()
    )

  /**
   * Changes to what is up are begun with the first save.
   */
  private def save(r: Repository, settings: Settings): RIO[BackendClient, Unit] =
    r.saved.fold(RepositoryEndpoint.add(NewRepository(r.repository, settings, r.up.map(_.settings))))(saved =>
      RepositoryEndpoint.change((saved.id, settings))
    )
