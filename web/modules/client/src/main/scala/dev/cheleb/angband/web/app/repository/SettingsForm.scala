package dev.cheleb.angband.web.app.repository

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, Session}
import dev.cheleb.angband.web.onboarding.*
import dev.cheleb.ziotapir.*
import zio.*

/**
 * A repository's profile and triggers, to write or to change.
 */
object SettingsForm:

  /**
   * A trigger while it's being written. `key` is its place in the page.
   */
  private final case class Draft(key: Int, label: String, command: String, profile: String, runAs: String):
    def trigger: Trigger = Trigger(label, CommandText.read(command), Option(profile).filter(_.nonEmpty), runAs)

  /**
   * What is in `first` comes before the settings.
   */
  def apply(
    initial: Settings,
    profiles: Signal[List[String]],
    submit: String,
    save: Settings => RIO[BackendClient, Unit],
    cancel: () => Unit
  )(first: Modifier[HtmlElement]*): HtmlElement =
    val drafts = Var(
      initial.triggers.zipWithIndex.map((t, key) =>
        Draft(key, t.label, CommandText.show(t.command), t.profile.getOrElse(""), t.runAs)
      )
    )
    val profile = Var(initial.profile.getOrElse(""))
    val error   = Var(Option.empty[String])
    val add     = () =>
      drafts.update(all => all :+ Draft(all.map(_.key).maxOption.fold(0)(_ + 1), "", "", "", RunAs.labeller))
    def wanted = Settings(Option(profile.now()).filter(_.nonEmpty), drafts.now().map(_.trigger))
    div(
      cls := "repository-form",
      first,
      field("Profile of its runs", choice(profiles, profile.signal, profile.writer, "None: each trigger has its own")),
      children <-- drafts.signal.split(_.key)((key, _, draft) =>
        trigger(
          draft,
          profiles,
          Observer[Draft => Draft](change => drafts.update(_.map(d => if d.key == key then change(d) else d))),
          () => drafts.update(_.filterNot(_.key == key))
        )
      ),
      button(typ := "button", cls := "link-button", "Add a trigger", onClick --> (_ => add())),
      ActionButton.errorText(error.signal),
      div(
        cls := "request-actions",
        ActionButton(save(wanted), error.writer)(cls := "scene-button", submit),
        button(typ                                   := "button", cls := "scene-button secondary", "Cancel", onClick --> (_ => cancel()))
      )
    )

  def field(name: String, control: HtmlElement, help: Modifier[HtmlElement]*): HtmlElement =
    label(cls := "repository-field", span(name), control, help)

  private def trigger(
    draft: Signal[Draft],
    profiles: Signal[List[String]],
    change: Observer[Draft => Draft],
    drop: () => Unit
  ): HtmlElement =
    fieldSet(
      legend("Trigger"),
      field(
        "Label, on GitHub",
        input(
          cls         := "scene-field",
          maxLength   := 50,
          placeholder := "angband:implement",
          controlled(
            value <-- draft.map(_.label),
            onInput.mapToValue --> change.contramap[String](text => _.copy(label = text))
          )
        )
      ),
      field(
        "Command, one argument on each line",
        textArea(
          cls         := "scene-field",
          rows        := 5,
          placeholder := "orca\nrun\nimplement_tested\n{{.Task}}",
          controlled(
            value <-- draft.map(_.command),
            onInput.mapToValue --> change.contramap[String](text => _.copy(command = text))
          )
        ),
        small(
          "No shell reads it: no quotes needed. ",
          code("{{.Task}}"),
          " is the issue's title and body; also ",
          code("{{.Number}}"),
          ", ",
          code("{{.Title}}"),
          ", ",
          code("{{.Body}}"),
          ", ",
          code("{{.URL}}"),
          ". ",
          code("\\n"),
          " is a line break inside an argument."
        )
      ),
      field(
        "Profile",
        choice(
          profiles,
          draft.map(_.profile),
          change.contramap[String](name => _.copy(profile = name)),
          "The repository's"
        )
      ),
      field(
        "Runs as",
        select(
          cls := "scene-field",
          children <-- Session.account
            .map(_.exists(_.admin))
            .combineWith(draft.map(_.runAs))
            .distinct
            .map((admin, chosen) =>
              RunAs.all
                .filter(word => admin || word == RunAs.labeller || word == chosen)
                .map(word => option(value := word, selected := word == chosen, RepositoryParts.runAs(word)))
            ),
          onChange.mapToValue --> change.contramap[String](word => _.copy(runAs = word))
        )
      ),
      button(typ := "button", cls := "link-button", "Take this trigger away", onClick --> (_ => drop()))
    )

  /**
   * One of the profiles, or none. A name that isn't among them (any more) stays
   * until another is chosen.
   */
  private def choice(
    profiles: Signal[List[String]],
    chosen: Signal[String],
    choose: Observer[String],
    none: String
  ): HtmlElement =
    select(
      cls := "scene-field",
      children <-- profiles
        .combineWith(chosen)
        .distinct
        .map((all, now) =>
          option(value := "", selected := now.isEmpty, none) ::
            (all ++ Option(now).filter(name => name.nonEmpty && !all.contains(name)))
              .map(name => option(value := name, selected := name == now, name))
        ),
      onChange.mapToValue --> choose
    )
