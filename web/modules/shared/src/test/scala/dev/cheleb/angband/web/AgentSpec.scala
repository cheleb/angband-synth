package dev.cheleb.angband.web

import dev.cheleb.angband.web.agent.{Agent, Grant, Workspace}
import zio.test.*

object AgentSpec extends ZIOSpecDefault:
  private def agent(repository: String) =
    Agent(repository, repository, "ready", None, Grant("accepted", None, None), Workspace("ready"))

  def spec = suite("the agents")(
    test("by organization, in alphabetical order, whatever the case") {
      val groups = Agent.byOrganization(List("org-b/web", "Acme/orca", "Org-B/api").map(agent))
      assertTrue(
        groups.map((organization, its) => (organization, its.map(_.name))) ==
          List(("Acme", List("Acme/orca")), ("org-b", List("org-b/web", "Org-B/api")))
      )
    },
    test("none")(assertTrue(Agent.byOrganization(Nil).isEmpty))
  )
