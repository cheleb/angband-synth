package dev.cheleb.angband.web.admin

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.util.UUID

/**
 * A user, as an admin sees them. `state` is angband-api's word (`pending`,
 * `active`, `suspended`), kept as text: it may add some. `you`: the admin
 * looking, whose own state angband-api doesn't let them change.
 * `organizations`: the GitHub organizations they are granted to work in,
 * lower-cased.
 */
final case class Member(
  id: UUID,
  github: String,
  githubId: Long,
  state: String,
  you: Boolean,
  federated: List[Federated],
  organizations: List[String]
) derives JsonCodec,
      Schema:

  def worksIn(owner: String): Boolean = organizations.exists(_.equalsIgnoreCase(owner))

  /**
   * What the organization's Claude and Gemini access covers for them there.
   */
  def access(owner: String): Federated =
    federated.find(_.owner.equalsIgnoreCase(owner)).getOrElse(Federated(owner, false, false))

object Member:
  /**
   * Who works in an organization, the suspended ones included: their grant
   * stays, for when they are let back in.
   */
  def workingIn(owner: String, members: List[Member]): List[Member] = members.filter(_.worksIn(owner))

  /**
   * Whom an admin may let in there.
   */
  def notIn(owner: String, members: List[Member]): List[Member] =
    members.filter(m => m.state == "active" && !m.worksIn(owner))

/**
 * The organization's Claude and Gemini access an admin granted a user in one
 * GitHub organization: for their agents, the runs their labels start, or both.
 */
final case class Federated(owner: String, agents: Boolean, runs: Boolean) derives JsonCodec, Schema:

  /** What it covers, in words; None when it's neither. */
  def covers: Option[String] =
    Option(List(Option.when(agents)("agents"), Option.when(runs)("runs")).flatten)
      .filter(_.nonEmpty)
      .map(_.mkString(" and "))

/**
 * What it covers from now on in one organization; neither takes it back.
 */
final case class FederatedChange(agents: Boolean, runs: Boolean) derives JsonCodec, Schema

object Federated:
  /**
   * The active users granted the organization's access in `owner`, each with
   * what for: whom linking it to a Google Cloud project, or to an Anthropic
   * organization, gives access at once.
   */
  def grantedIn(owner: String, members: List[Member]): List[String] =
    for
      m    <- members if m.state == "active"
      what <- m.access(owner).covers
    yield s"${m.github} ($what)"

  /**
   * A GitHub organization's login, as angband-api takes it.
   */
  val login = "^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$".r

/**
 * What an admin makes of a user: `active` (approved, or let back in) or
 * `suspended`.
 */
final case class MemberChange(state: String) derives JsonCodec, Schema

object MemberChange:
  val states: Set[String] = Set("active", "suspended")
