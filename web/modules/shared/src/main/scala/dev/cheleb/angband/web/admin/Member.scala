package dev.cheleb.angband.web.admin

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.util.UUID

/**
 * A user, as an admin sees them. `state` is angband-api's word (`pending`,
 * `active`, `suspended`), kept as text: it may add some. `you`: the admin
 * looking, whose own state angband-api doesn't let them change.
 */
final case class Member(id: UUID, github: String, githubId: Long, state: String, you: Boolean) derives JsonCodec, Schema

/**
 * What an admin makes of a user: `active` (approved, or let back in) or
 * `suspended`.
 */
final case class MemberChange(state: String) derives JsonCodec, Schema

object MemberChange:
  val states: Set[String] = Set("active", "suspended")
