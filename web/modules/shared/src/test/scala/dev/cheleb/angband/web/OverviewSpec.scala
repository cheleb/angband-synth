package dev.cheleb.angband.web

import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.agentimage.*
import dev.cheleb.angband.web.agentprofile.*
import dev.cheleb.angband.web.organizationrequest.WaitingOrganization
import zio.test.*

import java.time.OffsetDateTime
import java.util.UUID

object OverviewSpec extends ZIOSpecDefault:

  private def member(github: String, state: String) =
    Member(UUID(0, github.hashCode.toLong), github, 1, state, false, Nil, Nil)

  private def organization(owner: String, state: String = "ready", claude: AnthropicLink, gemini: GoogleLink) =
    GitHubOrganization(
      owner,
      true,
      state,
      Option.when(state != "ready")("why"),
      None,
      None,
      None,
      Some(claude),
      Some(gemini)
    )

  private val noClaude = AnthropicLink(None, "none", None)
  private val noGemini = GoogleLink(None, "none", None)
  private val acme     = AnthropicOrganization("acme", "ready", None)
  private val project  = GoogleProject("project", "ready", None)
  private val settings = ProfileSettings.empty
  private val applied  =
    AgentProfile("orca", None, Some(Applied(settings, Some("alice"), "image", "1Gi", exact = true)))
  private val saved = Saved(settings, "alice", OffsetDateTime.parse("2026-12-30T00:00:00Z"))

  private val image = AgentImage("agent-1", "example.org/agent:1", managed = true, "ready", harnesses = List("claude"))

  private def read[A](a: A): Overview.Read[A] = Some(Right(a))

  private val well = Overview(
    read(Nil),
    read(List(member("alice", "active"), member("carol", "suspended"))),
    read(List(organization("org-a", claude = AnthropicLink(Some("acme"), "ready", None), gemini = noGemini))),
    read(List(acme)),
    read(List(project)),
    read(List(applied)),
    read(AgentImages(List(image), Nil, enforced = true)),
    read(Nil)
  )

  private def says(o: Overview) = o.needs.map(n => n.what -> n.page)

  def spec = suite("the admins' overview")(
    test("all is well: nothing is linked is fine, and so is a suspended user") {
      assertTrue(
        well.allIsWell,
        well.counts == List("1 active user", "1 organization", "2 AI providers", "1 agent image", "1 profile")
      )
    },
    test("a list that hasn't answered, or couldn't be read, isn't well") {
      val waiting = well.copy(google = None)
      val failed  = well.copy(google = Some(Left("try again")))
      assertTrue(
        !waiting.allIsWell,
        !waiting.complete,
        failed.complete,
        !failed.allIsWell,
        failed.failures == List("The Google Cloud projects" -> "try again"),
        failed.counts == List("1 active user", "1 organization", "1 agent image", "1 profile")
      )
    },
    test("a list that couldn't be read doesn't hide what the others say") {
      val o = well.copy(asking = read(List("dan")), profiles = Some(Left("no")))
      assertTrue(says(o) == List("dan asks to join" -> "users"))
    },
    test("those who ask to join, on the web UI and with the CLI, once each") {
      val o = well.copy(asking = read(List("dan", "Erin")), members = read(List(member("erin", "pending"))))
      assertTrue(says(o) == List("2 people ask to join" -> "users"), o.needs.head.why.contains("dan, Erin"))
    },
    test("an organization that isn't ready, on its page") {
      val o = well.copy(organizations = read(List(organization("org-a", "refused", noClaude, noGemini))))
      assertTrue(says(o) == List("org-a: refused" -> "organizations/org-a"), o.needs.head.why.contains("why"))
    },
    test("who asks for an organization, and whether GitHub said they own it") {
      val at = OffsetDateTime.parse("2027-01-01T00:00:00Z")
      val o  = well.copy(asked =
        read(
          List(
            WaitingOrganization(UUID(0, 1), "org-x", "bob", None, true, at),
            WaitingOrganization(UUID(0, 2), "org-y", "dan", None, false, at)
          )
        )
      )
      assertTrue(
        says(o) == List("bob asks to onboard org-x" -> "organizations", "dan asks to onboard org-y" -> "organizations"),
        o.needs.map(_.why.exists(_.startsWith("its owner"))) == List(true, false)
      )
    },
    test("an organization its onboarder is making ready needs no admin, until it's too late") {
      def of(state: String, by: Option[UUID]) =
        organization("org-a", state, noClaude, noGemini).copy(detail = None, onboarder = by)
      def needs(o: GitHubOrganization) = says(well.copy(organizations = read(List(o)))).map(_._1)
      val bob                          = Some(UUID(0, 3))
      assertTrue(
        needs(of("approved", bob)).isEmpty,
        needs(of("installing", bob)).isEmpty,
        needs(of("installing", None)) == List("org-a: installing"),
        needs(of("expired", bob)) == List("org-a: expired")
      )
    },
    test("a refused provider is said once, with who is linked to it") {
      val o = well.copy(
        organizations =
          read(List(organization("org-a", claude = AnthropicLink(Some("acme"), "refused", None), gemini = noGemini))),
        anthropic = read(List(acme.copy(state = "refused", detail = Some("no rule"), linkedBy = List("org-a"))))
      )
      assertTrue(
        says(o) == List("Anthropic organization acme: refused" -> "ai-providers"),
        o.needs.head.why.contains("no rule; linked by org-a")
      )
    },
    test("a link to one that is gone, on the organization's page") {
      val o = well.copy(organizations =
        read(List(organization("org-a", claude = noClaude, gemini = GoogleLink(Some("gone"), "missing", None))))
      )
      assertTrue(says(o) == List("org-a: Gemini from gone: missing" -> "organizations/org-a"))
    },
    test("an image refused, and one that profiles name and isn't listed, where that stops their agents") {
      val refused = image.copy(state = "refused", detail = Some("not an agent image"))
      val list    = AgentImages(List(refused), List(UnlistedImage("docker.io/library/alpine:3", List("a", "b"))), true)
      val o       = well.copy(images = read(list))
      assertTrue(
        says(o) == List(
          "Agent image example.org/agent:1: refused"                -> "agent-images",
          "Agent image docker.io/library/alpine:3: not in the list" -> "agent-images"
        ),
        o.needs.last.why.contains("no agent starts with a, b"),
        says(well.copy(images = read(list.copy(enforced = false)))).size == 1
      )
    },
    test("profiles saved or changed, and not applied") {
      val o = well.copy(profiles =
        read(List(applied, AgentProfile("new", Some(saved), None), applied.copy(saved = Some(saved))))
      )
      assertTrue(
        says(o) == List(
          "Profile new: saved, not applied"          -> "agent-profiles",
          "Profile orca: changes saved, not applied" -> "agent-profiles"
        )
      )
    }
  )
