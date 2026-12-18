package dev.cheleb.angband.web.app.personal

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.agent.Choice
import dev.cheleb.angband.web.app.{ActionButton, Forms, UserPages}
import dev.cheleb.angband.web.http.endpoints.PersonalEndpoint
import dev.cheleb.angband.web.personal.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

import scala.scalajs.js

/**
 * The user's own: the credential each provider uses by default, and their
 * personal secrets. A value goes one way: its field is emptied as it is sent,
 * and the page is never given one back.
 */
object SettingsPage:

  def apply(): HtmlElement =
    div(
      cls := "agents-page settings-page",
      h1("Settings"),
      child <-- UserPages.forUsers(settings())
    )

  private def settings(): HtmlElement =
    val found  = Var(Option.empty[Personal])
    val error  = Var(Option.empty[String])
    val reload = PersonalEndpoint.get(()).map(p => found.set(Some(p)))
    div(
      onMountCallback(_ =>
        reload.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      ActionButton.errorText(error.signal),
      child <-- found.signal.map {
        case None           => p("Asking for your settings")
        case Some(personal) => div(credentials(personal, reload), secrets(personal, reload))
      }
    )

  private def credentials(personal: Personal, reload: RIO[BackendClient, Unit]): HtmlElement =
    val chosen = personal.providers.map(p => p -> Var(p.chosen))
    val error  = Var(Option.empty[String])
    // Read at each click, not now.
    def save =
      PersonalEndpoint.choose(Defaults(chosen.map((p, c) => p.name -> c.now()).toMap)) *> reload
    sectionTag(
      cls := "agent-sheet settings-section",
      h2("Default credentials"),
      p(cls := "agent-facts", "What your agents use, unless you choose another when you start one."),
      if chosen.isEmpty then p("Angband offers no choice of credential here.")
      else
        div(
          chosen.map((provider, choice) =>
            Forms.field(
              provider.name,
              Forms.choice(
                provider.choices.map(c => c.name -> (if c.personal then s"${c.name}, your own" else c.name)),
                choice
              ),
              child.maybe <-- choice.signal.map(c => provider.choices.find(_.name == c).map(uses(_, personal)))
            )
          ),
          ActionButton.errorText(error.signal),
          div(cls := "request-actions", ActionButton(save, error.writer)(cls := "scene-button", "Save"))
        )
    )

  private def uses(choice: Choice, personal: Personal): HtmlElement =
    val missing = choice.personal && !personal.secrets.exists(s => s.name == choice.secret && s.storedAt.isDefined)
    small(
      s"Uses ${if choice.personal then "your own " else ""}${choice.secret}, on ${choice.hosts.mkString(", ")}.",
      Option.when(missing)(strong(" You haven't stored it yet: below."))
    )

  private def secrets(personal: Personal, reload: RIO[BackendClient, Unit]): HtmlElement =
    sectionTag(
      cls := "agent-sheet settings-section",
      h2("Your secrets"),
      p(
        cls := "agent-facts",
        "Your own values, such as your Claude subscription's token. Your agents use them within a minute; ",
        "nobody can read them back, not even you: replace one instead."
      ),
      if personal.secrets.isEmpty then p("Angband has no personal secret here.")
      else ul(cls := "personal-secrets", personal.secrets.map(secret(_, reload)))
    )

  private def secret(secret: PersonalSecret, reload: RIO[BackendClient, Unit]): HtmlElement =
    val typed = Var("")
    val error = Var(Option.empty[String])
    def store =
      val sent = typed.now()
      // Emptied as it is sent, whatever the answer: the page keeps no value.
      typed.set("")
      if sent.isEmpty then ZIO.succeed(error.set(Some("Paste its value first")))
      else PersonalEndpoint.store((secret.name, SecretValue(sent))) *> reload
    li(
      cls := "personal-secret",
      h3(secret.name),
      p(
        cls := "agent-facts",
        secret.storedAt.fold("Not stored.")(at =>
          s"Stored ${new js.Date(at.toInstant.toEpochMilli.toDouble).toLocaleString()}."
        ),
        if secret.usedBy.isEmpty then "" else s" Used by ${secret.usedBy.mkString(", ")}."
      ),
      input(
        cls          := "scene-field",
        typ          := "password",
        autoComplete := "off",
        spellCheck   := false,
        maxLength    := SecretValue.maxLength,
        aria.label   := s"A new value of ${secret.name}",
        placeholder  := (if secret.storedAt.isDefined then "A new value" else "Its value"),
        controlled(value <-- typed.signal, onInput.mapToValue --> typed.writer)
      ),
      ActionButton.errorText(error.signal),
      div(
        cls := "request-actions",
        ActionButton(store, error.writer)(
          cls := "scene-button",
          if secret.storedAt.isDefined then "Replace" else "Store"
        ),
        Option.when(secret.storedAt.isDefined)(
          Forms.asking("Delete", error.writer)(
            p(s"Delete your ${secret.name}? Your agents lose it within a minute.")
          )(
            ActionButton(PersonalEndpoint.forget(secret.name) *> reload, error.writer)(
              cls := "scene-button",
              "Delete it"
            )
          )
        )
      )
    )
