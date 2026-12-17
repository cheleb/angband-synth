package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.agent.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

object AgentEndpoint extends BaseEndpoint:

  val name: EndpointInput.PathCapture[String] = Names.in("agent")

  private val agents = baseEndpoint.tag("agents")

  val list: PublicEndpoint[Unit, Throwable, List[Agent], Any] = agents
    .name("agents")
    .get
    .in("agents")
    .out(jsonBody[List[Agent]])
    .description("The user's agents")

  val one: PublicEndpoint[String, Throwable, Agent, Any] = agents
    .name("agent")
    .get
    .in("agents" / name)
    .out(jsonBody[Agent])
    .description("One agent")

  /**
   * Not under `agents`, where any name is an agent's.
   */
  val choices: PublicEndpoint[Unit, Throwable, StartChoices, Any] = agents
    .name("choices")
    .get
    .in("agent-choices")
    .out(jsonBody[StartChoices])
    .description("The profiles and the credentials a new agent may have")

  val begin: PublicEndpoint[(String, NewAgent), Throwable, Unit, Any] = agents
    .name("start")
    .post
    .in("agents" / name / start)
    .in(jsonBody[NewAgent])
    .description("Start an agent, or resume a start. It goes on without the page, which can follow it")

  val extend: PublicEndpoint[(String, Extension), Throwable, Expiry, Any] = agents
    .name("extend")
    .post
    .in("agents" / name / "extend")
    .in(jsonBody[Extension])
    .out(jsonBody[Expiry])
    .description("Move its grant's expiry to now plus this long")

  /**
   * `keepWorkspace` has no default: deleting what nobody pushed is asked for.
   */
  val stop: PublicEndpoint[(String, Boolean), Throwable, Unit, Any] = agents
    .name("stop")
    .delete
    .in("agents" / name)
    .in(query[Boolean]("keepWorkspace"))
    .description("Stop it. Its workspace is kept, or deleted with what nobody pushed")

  /**
   * Its decisions, live: a stream of `decision` events, for the browser's own
   * `EventSource`. Declared on the server only, as a page can't type a stream.
   */
  def decisionsPath(agent: String): String = s"/api/agents/$agent/$decisions"
  def decisions                            = "decisions"
  val decisionEvent                        = "decision"

  /**
   * Its start, live, the same way: a `start` event now and at each change, with
   * a whole `Start`, or `null` when there is none.
   */
  def startPath(agent: String): String = s"/api/agents/$agent/$start"
  def start                            = "start"
  val startEvent                       = "start"
