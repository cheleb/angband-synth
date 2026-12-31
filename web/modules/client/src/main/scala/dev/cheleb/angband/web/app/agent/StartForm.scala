package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.agent.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, HarnessLogo, RepositoryField}
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import frontroute.BrowserNavigation
import zio.*

/**
 * A new agent: its repository, what it may use, and for how long.
 */
object StartForm:

  private val named = "[a-z0-9]([-a-z0-9]{0,48}[a-z0-9])?".r

  def apply(close: () => Unit): HtmlElement =
    val choices = Var(Option.empty[StartChoices])
    val error   = Var(Option.empty[String])
    div(
      cls := "agent-sheet repository-new",
      onMountCallback(_ =>
        AgentEndpoint
          .choices(())
          .map(all => choices.set(Some(all)))
          .catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure)))))
          .run
      ),
      ActionButton.errorText(error.signal),
      child <-- choices.signal.map {
        case None =>
          div(
            p("Asking what an agent may use"),
            button(typ := "button", cls := "scene-button secondary", "Cancel", onClick --> (_ => close()))
          )
        case Some(all) => form(all, close)
      }
    )

  private def form(choices: StartChoices, close: () => Unit): HtmlElement =
    val repository  = Var("")
    val name        = Var("")
    val profile     = Var(choices.defaultProfile)
    val lasting     = Var(Durations.usual)
    val credentials = choices.providers.map(p => p -> Var(p.chosen))
    // The profile's harness's: another provider's credential is refused.
    def offered(profile: String) = choices.providersOf(profile).map(_.name).toSet
    val error                    = Var(Option.empty[String])

    def start =
      val agent = Option(name.now().trim).filter(_.nonEmpty).getOrElse(NewAgent.nameFor(repository.now()))
      if repository.now().trim.isEmpty then
        ZIO.succeed(error.set(Some("Which repository? Choose its organization, and write its name")))
      else if !named.matches(agent) then
        ZIO.succeed(
          error.set(
            Some(
              s"An agent can't be named \"$agent\": give it a name with lower-case letters, digits and dashes, 50 at most"
            )
          )
        )
      else
        AgentEndpoint.begin(
          (
            agent,
            NewAgent(
              repository.now().trim,
              Some(profile.now()),
              lasting.now().toInt,
              credentials.collect {
                case (p, chosen) if offered(profile.now()).contains(p.name) => p.name -> chosen.now()
              }.toMap
            )
          )
        ) *> ZIO.succeed(BrowserNavigation.pushState(url = AgentParts.address(agent)))

    div(
      cls := "repository-form",
      RepositoryField(
        repository,
        "Cloned into the agent's workspace. Angband's GitHub App must have access to it.",
        Some(profile)
      ),
      Forms.field(
        "Name",
        input(
          cls       := "scene-field",
          maxLength := 50,
          placeholder <-- repository.signal.map(r => Option(NewAgent.nameFor(r)).filter(_.nonEmpty).getOrElse("name")),
          controlled(value <-- name.signal, onInput.mapToValue --> name.writer)
        ),
        small("The repository's, unless you give another.")
      ),
      Forms.field(
        "Profile",
        Forms.choice(choices.profiles.map(p => p.name -> p.name), profile),
        child.maybe <-- profile.signal.map(chosen => choices.profiles.find(_.name == chosen).map(reach))
      ),
      children <-- profile.signal
        .map(offered)
        .distinct
        .map(names => credentials.filter((p, _) => names.contains(p.name)).map(credential)),
      Forms.field(
        "For how long",
        Durations.choice(lasting),
        small("After that it reaches nothing, until you extend it.")
      ),
      ActionButton.errorText(error.signal),
      div(
        cls := "request-actions",
        ActionButton(start, error.writer)(cls := "scene-button", "Start"),
        button(typ                            := "button", cls := "scene-button secondary", "Cancel", onClick --> (_ => close()))
      )
    )

  private def credential(provider: Provider, chosen: Var[String]): HtmlElement =
    Forms.field(
      s"Credential for ${provider.name}",
      Forms.choice(
        provider.choices.map(c => c.name -> (if c.personal then s"${c.name}, your own" else c.name)),
        chosen
      ),
      child.maybe <-- chosen.signal.map(c =>
        provider.choices.find(_.name == c).map(c => small(s"Uses ${c.secret}, on ${c.hosts.mkString(", ")}."))
      )
    )

  private def reach(profile: Profile): HtmlElement =
    small(
      profile.harness.map(h => span("Runs ", HarnessLogo.named(h), ". ")),
      s"Uses ${if profile.secrets.isEmpty then "no secret" else profile.secrets.mkString(", ")}. ",
      s"Reaches ${if profile.hosts.isEmpty then "nothing" else profile.hosts.mkString(", ")}."
    )
