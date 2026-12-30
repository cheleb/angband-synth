package dev.cheleb.angband.web

import dev.cheleb.angband.web.admin.*
import zio.test.*

import java.util.UUID

object MemberSpec extends ZIOSpecDefault:

  private def member(github: String, state: String, organizations: List[String], federated: Federated*) =
    Member(UUID(0, github.hashCode.toLong), github, 1, state, false, federated.toList, organizations)

  private val alice   = member("alice", "active", List("acme"), Federated("acme", agents = true, runs = true))
  private val bob     = member("bob", "active", List("acme", "other"), Federated("other", agents = true, runs = false))
  private val carol   = member("carol", "suspended", List("acme"), Federated("acme", agents = true, runs = false))
  private val dan     = member("dan", "active", Nil)
  private val erin    = member("erin", "pending", Nil)
  private val members = List(alice, bob, carol, dan, erin)

  def spec = suite("who works in an organization")(
    test("those granted it, whatever its case on GitHub, the suspended ones too") {
      assertTrue(Member.workingIn("Acme", members) == List(alice, bob, carol))
    },
    test("only an active user who isn't there may be let in") {
      assertTrue(Member.notIn("Acme", members) == List(dan), Member.notIn("Other", members) == List(alice, dan))
    },
    test("what the organization's access covers, there and not elsewhere") {
      assertTrue(
        alice.access("Acme").covers.contains("agents and runs"),
        bob.access("Acme").covers.isEmpty,
        bob.access("Other").covers.contains("agents")
      )
    },
    test("a link gives access at once to the active users granted it") {
      assertTrue(Federated.grantedIn("Acme", members) == List("alice (agents and runs)"))
    }
  )
