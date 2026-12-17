package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.agent.Agent
import dev.cheleb.angband.web.app.{ActionButton, UserPages}
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*

/**
 * The user's agents.
 */
object AgentsPage:

  def apply(): HtmlElement =
    div(cls := "agents-page", h1("Your agents"), child <-- UserPages.forUsers(agents()))

  private def agents(): HtmlElement =
    val found = Var(Option.empty[List[Agent]])
    val error = Var(Option.empty[String])
    div(
      UserPages.readAgain(AgentEndpoint.list(()), found.writer.contramapSome, error.writer),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal
        .combineWith(error.signal)
        .map {
          case (None, None)      => Some(p("Asking for your agents"))
          case (Some(Nil), None) => Some(none)
          case _                 => None
        },
      ul(children <-- found.signal.map(_.getOrElse(Nil)).split(_.name)((name, _, agent) => item(name, agent)))
    )

  /**
   * Starting one from here comes later (phase 8, step 10).
   */
  private def none: HtmlElement =
    div(
      p("You have no agent running. Start one with the command line:"),
      pre("angband up <owner/repo>")
    )

  private def item(name: String, agent: Signal[Agent]): HtmlElement =
    li(
      div(
        cls := "agent-head",
        h2(a(href := AgentParts.address(name), name)),
        child <-- agent.map(AgentParts.state)
      ),
      p(
        cls := "agent-facts",
        child <-- agent.map(a => UserPages.repository(a.repository)),
        " · ",
        child <-- agent.map(AgentParts.grant)
      ),
      child.maybe <-- agent.map(_.detail.map(p(cls := "agent-detail", _)))
    )
