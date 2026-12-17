package dev.cheleb.angband.web.app.repository

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.RepositoryEndpoint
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
    val adding   = Var(false)
    val list     = RepositoryEndpoint.list(())
    val reload   = list.map(all => found.set(Some(all)))
    div(
      // Without their names, a form still shows those chosen before.
      onMountCallback(_ => RepositoryEndpoint.profiles(()).map(profiles.set).ignore.run),
      UserPages.readAgain(list, found.writer.contramapSome, error.writer),
      p(
        cls := "agent-facts",
        "Once a repository is up, putting one of its labels on an issue, on GitHub, starts a run. ",
        "Saving one here starts nothing."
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
          .split(r => r.saved.fold(r.repository)(_.id.toString))((_, _, one) => item(one, profiles.signal, reload))
      )
    )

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
        Forms.field(
          "Repository",
          input(
            cls         := "scene-field",
            placeholder := "owner/name",
            controlled(value <-- name.signal, onInput.mapToValue --> name.writer)
          ),
          small(
            "You must be its admin on GitHub, and Angband's GitHub App must be installed there. That's checked when it goes up."
          )
        )
      )
    )

  private def item(
    repository: Signal[Repository],
    profiles: Signal[List[String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    // As it was when they pressed Change: a list read again meanwhile must not take away what they write.
    val editing = Var(Option.empty[Repository])
    val error   = Var(Option.empty[String])
    li(
      child <-- editing.signal.flatMapSwitch {
        case Some(r) => Val(edit(r, profiles, reload, () => editing.set(None)))
        // Only when it changed: nor the button being pressed.
        case None => repository.distinct.map(show(_, editing, error, reload))
      },
      ActionButton.errorText(error.signal)
    )

  private def head(r: Repository): HtmlElement =
    div(cls := "agent-head", h2(UserPages.repository(r.repository)), RepositoryParts.chips(r))

  private def show(
    r: Repository,
    editing: Var[Option[Repository]],
    error: Var[Option[String]],
    reload: RIO[BackendClient, Unit]
  ): HtmlElement =
    div(
      head(r),
      facts(r),
      r.up.flatMap(_.detail).map(p(cls := "bad-text", _)),
      r.up
        .map(_.running)
        .filter(issues => issues.nonEmpty && canGoDown(r))
        .map(RepositoryParts.waiting(r.repository, _)),
      (r.status, r.saved, r.up) match
        case (Status.Changed | Status.SomeoneElses, Some(saved), Some(up)) if !up.settings.sameAs(saved.settings) =>
          List(
            RepositoryParts.settings(Some("What runs"), up.settings),
            RepositoryParts.settings(Some("What is saved"), saved.settings)
          )
        case _ => r.up.map(_.settings).orElse(r.saved.map(_.settings)).map(RepositoryParts.settings(None, _)).toList
      ,
      div(cls := "request-actions", actions(r, editing, error, reload))
    )

  private def facts(r: Repository): Option[HtmlElement] =
    val saved    = r.saved.filterNot(_ => r.mine).map(s => s"saved by ${s.addedBy}")
    val declared =
      r.up.filterNot(_ => r.status == Status.Up || r.status == Status.Changed).map(RepositoryParts.declaredBy)
    Option.when(saved.isDefined || declared.isDefined)(
      p(cls := "agent-facts", (saved ++ declared).mkString(" · ").capitalize)
    )

  private def canGoDown(r: Repository): Boolean = r.status == Status.Up || r.status == Status.Changed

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
    (r.saved, r.up) match
      case (Some(saved), up) =>
        val ups = r.status match
          case Status.Down if r.mine    => List(does("Up", first, RepositoryEndpoint.up(saved.id)))
          case Status.Changed if r.mine =>
            does("Apply", first, RepositoryEndpoint.up(saved.id)) ::
              up.map(u => does("Keep what runs", other, RepositoryEndpoint.change((saved.id, u.settings)))).toList
          case _ => Nil
        val down = Option.when(canGoDown(r))(
          does("Down", other, RepositoryEndpoint.down(saved.id), off = up.exists(_.running.nonEmpty))
        )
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
        val forget = Option.when(!canGoDown(r))(does("Forget", other, RepositoryEndpoint.forget(saved.id)))
        ups ++ down ++ change ++ forget
      case (None, Some(up)) if r.mine || up.declaredBy.isEmpty =>
        List(does("Save it here", first, RepositoryEndpoint.add(NewRepository(r.repository, up.settings))))
      case _ => Nil

  private def fixed(name: String): HtmlElement =
    button(typ := "button", cls := "scene-button secondary", disabled := true, name)

  private def edit(
    r: Repository,
    profiles: Signal[List[String]],
    reload: RIO[BackendClient, Unit],
    close: () => Unit
  ): HtmlElement =
    div(
      head(r),
      r.saved.map(saved =>
        SettingsForm(
          saved.settings,
          profiles,
          "Save",
          settings => RepositoryEndpoint.change((saved.id, settings)) *> reload *> ZIO.succeed(close()),
          close
        )()
      )
    )
