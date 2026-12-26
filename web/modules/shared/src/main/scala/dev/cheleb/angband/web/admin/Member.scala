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
      Schema

/**
 * The organization's Claude access an admin granted a user in one GitHub
 * organization: for their agents, the runs their labels start, or both.
 */
final case class Federated(owner: String, agents: Boolean, runs: Boolean) derives JsonCodec, Schema

/**
 * What it covers from now on in one organization; neither takes it back.
 */
final case class FederatedChange(agents: Boolean, runs: Boolean) derives JsonCodec, Schema

object Federated:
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
