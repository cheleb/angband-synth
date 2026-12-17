package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.agent.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

object AgentEndpoint extends BaseEndpoint:

  /**
   * `Name`, in `api/openapi.yaml`: it goes into a path of angband-api's.
   */
  val name: EndpointInput.PathCapture[String] = path[String]("agent")
    .validate(Validator.pattern[String]("[a-z0-9]([-a-z0-9]*[a-z0-9])?").and(Validator.maxLength(50)))

  val list: PublicEndpoint[Unit, Throwable, List[Agent], Any] = baseEndpoint
    .tag("agents")
    .name("agents")
    .get
    .in("agents")
    .out(jsonBody[List[Agent]])
    .description("The user's agents")

  val one: PublicEndpoint[String, Throwable, Agent, Any] = baseEndpoint
    .tag("agents")
    .name("agent")
    .get
    .in("agents" / name)
    .out(jsonBody[Agent])
    .description("One agent")

  /**
   * Its decisions, live: a stream of `decision` events, for the browser's own
   * `EventSource`. Declared on the server only, as a page can't type a stream.
   */
  def decisionsPath(agent: String): String = s"/api/agents/$agent/$decisions"
  val decisions                            = "decisions"
  val decisionEvent                        = "decision"
