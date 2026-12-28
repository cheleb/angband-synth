package dev.cheleb.angband.web

import dev.cheleb.angband.web.agent.{NewAgent, Profile, Provider, StartChoices}
import zio.test.*

object NewAgentSpec extends ZIOSpecDefault:
  def spec = suite("a new agent")(named, offered)

  private val named = test("an agent is named after its repository, as with the command line")(
    assertTrue(
      NewAgent.nameFor(" AngbandSpikeOrg/Angband-Scala ") == "angband-scala",
      NewAgent.nameFor("orca") == "orca",
      NewAgent.nameFor("") == ""
    )
  )

  private val offered =
    test("a profile's agents are offered its harness's credentials, and all of them if it isn't known") {
      val profiles = List(
        Profile("claudes", Nil, Nil, Some("claude"), Some(List("anthropic"))),
        Profile("bare", Nil, Nil, Some("bare"), Some(Nil)),
        Profile("old", Nil, Nil)
      )
      val choices       = StartChoices("claudes", profiles, List("anthropic", "other").map(Provider(_, "personal", Nil)))
      def of(p: String) = choices.providersOf(p).map(_.name)
      assertTrue(of("claudes") == List("anthropic"), of("bare").isEmpty, of("old") == List("anthropic", "other"))
    }
