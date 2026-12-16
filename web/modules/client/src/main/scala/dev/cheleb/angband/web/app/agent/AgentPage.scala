package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agent.Agent
import dev.cheleb.angband.web.app.ActionButton
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*

/**
 * One agent, and what it asks the gateway.
 */
object AgentPage:

  def apply(name: String): HtmlElement =
    div(
      cls := "agents-page",
      p(a(href := s"/${Pages.agents}", "Your agents")),
      h1(name),
      child <-- AgentParts.forUsers(agent(name))
    )

  private def agent(name: String): HtmlElement =
    val found = Var(Option.empty[Agent])
    val error = Var(Option.empty[String])
    div(
      AgentParts.readAgain(AgentEndpoint.one(name), found.writer.contramapSome, error.writer),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map(_.map(facts)),
      // Only once there is such an agent.
      child.maybe <-- found.signal.map(_.isDefined).distinct.map(Option.when(_)(Decisions(name)))
    )

  private def facts(agent: Agent): HtmlElement =
    dl(
      cls := "agent-sheet",
      field("State", span(AgentParts.state(agent), agent.detail.map(d => s" $d"))),
      field("Repository", AgentParts.repository(agent)),
      field("Grant", AgentParts.grant(agent)),
      field("Workspace", span(agent.workspace.state.capitalize))
    )

  private def field(name: String, value: HtmlElement) = div(dt(name), dd(value))
