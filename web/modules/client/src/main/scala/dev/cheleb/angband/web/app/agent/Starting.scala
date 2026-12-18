package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.agent.{Start, StartEnd}
import dev.cheleb.angband.web.app.{ActionButton, UserPages}
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*

/**
 * An agent's start: its steps as they come, and how it ended.
 */
object Starting:

  def apply(name: String, start: Start): HtmlElement =
    val error = Var(Option.empty[String])
    sectionTag(
      cls := "agent-start",
      div(
        cls := "agent-head",
        h2("Start"),
        span(
          role := "status",
          start.end match
            case None                    => UserPages.chip("busy", "going on")
            case Some(StartEnd(None))    => UserPages.chip("good", "done")
            case Some(StartEnd(Some(_))) => UserPages.chip("bad", "stopped")
        )
      ),
      Option.when(start.end.isEmpty)(p(cls := "agent-facts", "It goes on if you leave this page.")),
      ol(start.steps.map(li(_))),
      start.end
        .flatMap(_.problem)
        .map(problem =>
          div(
            p(cls   := "bad-text", role := "alert", problem),
            div(cls := "request-actions", tryAgain(name, start, error))
          )
        ),
      ActionButton.errorText(error.signal)
    )

  private def tryAgain(name: String, start: Start, error: Var[Option[String]]): HtmlElement =
    ActionButton(AgentEndpoint.begin((name, start.wanted)), error.writer)(cls := "scene-button", "Try again")
