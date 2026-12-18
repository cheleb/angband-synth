package dev.cheleb.angband.web

import dev.cheleb.angband.web.agent.NewAgent
import zio.test.*

object NewAgentSpec extends ZIOSpecDefault:
  def spec = test("an agent is named after its repository, as with the command line")(
    assertTrue(
      NewAgent.nameFor(" AngbandSpikeOrg/Angband-Scala ") == "angband-scala",
      NewAgent.nameFor("orca") == "orca",
      NewAgent.nameFor("") == ""
    )
  )
