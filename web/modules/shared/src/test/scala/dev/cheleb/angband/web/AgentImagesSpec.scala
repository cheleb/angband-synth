package dev.cheleb.angband.web

import dev.cheleb.angband.web.agentimage.*
import zio.test.*

object AgentImagesSpec extends ZIOSpecDefault:

  private def image(full: String, state: String, harnesses: String*) =
    AgentImage(full, full, managed = true, state, harnesses = harnesses.toList)

  private val claude  = image("docker.io/library/agent-claude:dev", "ready", "claude")
  private val both    = image("ghcr.io/acme/agent:1", "ready", "antigravity", "claude")
  private val gone    = image("ghcr.io/acme/old:1", "refused", "claude").copy(detail = Some("can't be pulled"))
  private val waiting = image("ghcr.io/acme/new:1", "inspecting")
  private val list    = AgentImages(List(claude, both, gone, waiting), Nil, enforced = true)

  def spec = suite("the images agents may run")(
    test("a profile chooses among the ready ones that have its harness") {
      assertTrue(
        list.choices("claude") == List(claude, both),
        list.choices("antigravity") == List(both),
        list.choices("opencode") == Nil
      )
    },
    test("why one doesn't fit, however its name is written") {
      assertTrue(
        list.refusal("agent-claude:dev", "claude").isEmpty,
        list.refusal("agent-claude:dev", "antigravity").exists(_.contains("harness antigravity")),
        list.refusal("ghcr.io/acme/old:1", "claude").contains("it was refused: can't be pulled"),
        list.refusal("ghcr.io/acme/new:1", "claude").exists(_.contains("inspected")),
        list.refusal("alpine:3", "claude").contains("it isn't in the list")
      )
    },
    test("an image's full name, as angband-api says it") {
      val digest = "sha256:" + "0" * 64
      assertTrue(
        AgentImage.fullName(" agent:dev ") == "docker.io/library/agent:dev",
        AgentImage.fullName("agent") == "docker.io/library/agent:latest",
        AgentImage.fullName("acme/agent:1") == "docker.io/acme/agent:1",
        AgentImage.fullName("docker.io/agent:1") == "docker.io/library/agent:1",
        AgentImage.fullName("index.docker.io/acme/agent:1") == "docker.io/acme/agent:1",
        AgentImage.fullName("localhost:5000/agent") == "localhost:5000/agent:latest",
        AgentImage.fullName("localhost/agent:1") == "localhost/agent:1",
        AgentImage.fullName(s"ghcr.io/acme/agent@$digest") == s"ghcr.io/acme/agent@$digest",
        AgentImage.fullName(s"ghcr.io/acme/agent:1@$digest") == s"ghcr.io/acme/agent:1@$digest"
      )
    }
  )
