package dev.cheleb.angband.web.fake

import dev.cheleb.angband.web.angbandapi.*
import zio.*

import java.time.OffsetDateTime

/**
 * What the fake holds when it starts (`FAKE_SCENARIO`), or after
 * `POST /fake/reset?scenario=<name>`. The specs don't use them: they start from
 * the default users and set what each needs.
 */
enum Scenario:

  /**
   * An Angband just installed: Alice, its admin, and its configuration's
   * profiles. Nothing else.
   */
  case Empty

  /**
   * A little of everything: the GitHub page's accounts, four agents and five
   * runs of Alice's, two organizations, two Anthropic organizations and two
   * Google Cloud projects (one ready, one refused), two repositories.
   */
  case Default

  /**
   * The default, and lists long enough to scroll: twelve agents of Alice's and
   * three of Bob's, forty more runs, a thousand lines of output, four
   * organizations, three Anthropic organizations, three Google Cloud projects,
   * an image being inspected, pending sign-ups.
   */
  case Busy

  def name: String = toString.toLowerCase

  private[fake] def seed(fake: FakeAngbandApi, now: OffsetDateTime): UIO[Unit] =
    import FakeAngbandApi.*
    this match
      case Empty =>
        fake.change(
          _.copy(users = List(userOf(alice, UserState.active)), organizations = Nil, anthropic = Nil, google = Nil)
        )
      case Default =>
        // Alice has a choice of organizations, Bob has one, whoever joins has none.
        val users = defaultUsers.map(u => if u.github == alice.github then workingIn(u, "angband", "org-b") else u)
        fake.change(_.copy(users = users)) *> samples(fake, now)
      case Busy => Default.seed(fake, now) *> busy(fake, now)

object Scenario:

  def named(name: String): Either[String, Scenario] =
    values.find(_.name == name).toRight(s"one of ${values.map(_.name).mkString(", ")}, not $name")

/**
 * More of everything, for `Busy`.
 */
private def busy(fake: FakeAngbandApi, now: OffsetDateTime): UIO[Unit] =
  import FakeAngbandApi.*
  val names = List("beacon", "lantern", "compass", "harbor", "quill", "ledger", "anvil", "kiln")

  def agent(name: String, i: Int): Agent =
    val repository = s"angband/$name"
    i % 4 match
      case 0 => agentOf(name, repository, expiresAt = Some(now.plusHours(i + 1L)))
      case 1 => agentOf(name, repository, "starting").copy(detail = Some("waiting for its workspace"))
      case 2 => agentOf(name, repository, expiresAt = Some(now.minusMinutes(5L * i))) // its grant has expired
      case _ => agentOf(name, repository, "failing").copy(detail = Some("its pod keeps restarting"))

  def run(i: Int): Run =
    val name  = names(i % names.size)
    val issue = Some(RunTrigger("angband:implement", 100 + i))
    val done  = Run(
      f"$name-${0x10000 + i * 4099}%05x",
      s"angband/$name",
      "succeeded",
      Some(now.minusMinutes(37L * i + 10)),
      Some(60 + (i * 97) % 1800),
      exitCode = Some(0),
      harness = Some(if i % 5 == 0 then "antigravity" else "claude")
    )
    if i < 2 then done.copy(state = "running", durationSeconds = Some(30 + 60 * i), exitCode = None, trigger = issue)
    else
      i % 6 match
        case 1 => done.copy(state = "failed", exitCode = Some(1 + i % 2))
        case 3 =>
          done.copy(state = "deadlineExceeded", durationSeconds = Some(3600), exitCode = None, reason = Some(gone))
        case 4 => done.copy(trigger = issue)
        case 5 => done.copy(state = "failed", exitCode = Some(2), trigger = issue)
        case _ => done

  val alices        = (0 until 30).map(run)
  val bobs          = (30 until 36).map(run)
  val organizations = (36 until 40).map(run)
  val others        = List(
    ("faye", 90011L, UserState.active),
    ("gus", 90012L, UserState.active),
    ("hana", 90013L, UserState.pending),
    ("ivan", 90014L, UserState.pending),
    ("jun", 90015L, UserState.suspended)
  )
  val trigger =
    RepositoryTrigger("angband:implement", List("orca", "run", "implement_tested", "{{.Task}}"), Some("orca"))
  val long = (1 to 1000).map(n => s"line $n: \u001b[33mcompiling\u001b[0m module $n of 1000\n").mkString

  fake.change(s =>
    s.copy(
      users = s.users ++ others.map((github, id, state) => User(idOf(id), github, id, state, createdAt = Some(since))),
      agents = s.agents
        .updatedWith(idOf(alice.githubId))(old => Some(old.getOrElse(Nil) ++ names.zipWithIndex.map(agent)))
        .updated(idOf(bob.githubId), names.take(3).zipWithIndex.map((n, i) => agent(n, i))),
      runs = s.runs
        .updatedWith(idOf(alice.githubId))(old => Some(old.getOrElse(Nil) ++ alices))
        .updated(idOf(bob.githubId), bobs.toList),
      organizationRuns = s.organizationRuns ++ organizations,
      organizations = s.organizations ++ List(
        Organization(
          "lantern-works",
          managed = true,
          "ready",
          app = Some("Iv23.angband-lantern-works"),
          installationId = Some("5151"),
          anthropic = Some(AnthropicLink(Some("acme"), "ready")),
          google = Some(GoogleLink(Some("gemini-dev"), "ready"))
        ),
        Organization(
          "compass-co",
          managed = true,
          "ready",
          app = Some("Iv23.angband-compass-co"),
          installationId = Some("5252"),
          anthropic = Some(AnthropicLink(Some("other"), "refused", Some("Refused: Anthropic refused the exchange"))),
          google = Some(GoogleLink(state = "none"))
        )
      ),
      anthropic = s.anthropic :+ AnthropicOrganization("globex", "checking", managed = true),
      google = s.google :+ GoogleCloudProject("globex-gemini", "checking", managed = true),
      images = s.images :+ AgentImage("agent-new", "ghcr.io/globex/agent:2", managed = true, "inspecting")
    )
  ) *>
    ZIO.foreachDiscard(names.take(5))(n => fake.declare(Some(alice), s"angband/$n", trigger)) *>
    fake.running("angband/beacon", 101, 107) *>
    ZIO.foreachDiscard((alices ++ bobs ++ organizations).zipWithIndex) { (r, i) =>
      fake.write(r.name, s"Cloning ${r.repository}\n" + (if i == 2 then long else s"All ${40 + i} tests pass.\n"))
    }
