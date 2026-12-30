package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agent.{Agent, Expiry, Start}
import dev.cheleb.angband.web.app.{ActionButton, LiveStream, UserPages}
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*
import zio.json.*

/**
 * One agent: its start, what can be done with it, and what it asks the gateway.
 */
object AgentPage:

  def apply(name: String): HtmlElement =
    div(
      cls := "agents-page",
      p(a(href := s"/${Pages.agents}", "Your agents")),
      h1(name),
      child <-- UserPages.forUsers(agent(name))
    )

  private def agent(name: String): HtmlElement =
    val found     = Var(Option.empty[Agent])
    val error     = Var(Option.empty[String])
    val start     = Var(Option.empty[Start])
    val following = LiveStream(AgentEndpoint.startPath(name))(
      AgentEndpoint.startEvent -> (_.fromJson[Option[Start]].foreach(start.set))
    )
    // While it starts, or if it couldn't, there may be no such agent: the start says more.
    val missing = error.signal.combineWith(found.signal, start.signal).map { (problem, agent, begun) =>
      problem.filterNot(_ => agent.isEmpty && begun.isDefined)
    }
    div(
      following.whileMounted,
      UserPages.readAgain(AgentEndpoint.one(name), found.writer.contramapSome, error.writer),
      ActionButton.errorText(missing),
      child.maybe <-- found.signal.map(_.map(facts)),
      child.maybe <-- start.signal.map(_.map(Starting(name, _))),
      // Only once there is such an agent.
      children <-- found.signal
        .map(_.isDefined)
        .distinct
        .map(if _ then
          List(AgentActions(name, found.signal.map(_.flatMap(_.harness)), extended(found, _)), Decisions(name))
        else Nil)
    )

  private def extended(found: Var[Option[Agent]], to: Expiry): Unit =
    found.update(_.map(a => a.copy(grant = a.grant.copy(expiresAt = Some(to.expiresAt)))))

  private def facts(agent: Agent): HtmlElement =
    dl(
      cls := "agent-sheet",
      UserPages.field("State", span(AgentParts.state(agent), agent.detail.map(d => s" $d"))),
      UserPages.field("Repository", UserPages.repository(agent.repository)),
      UserPages.field("Harness", AgentParts.harness(agent)),
      UserPages.field("Grant", AgentParts.grant(agent)),
      UserPages.field("Workspace", span(agent.workspace.state.capitalize))
    )
