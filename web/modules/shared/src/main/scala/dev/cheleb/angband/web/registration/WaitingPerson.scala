package dev.cheleb.angband.web.registration

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * Someone who asked to join, as an admin sees them.
 */
final case class WaitingPerson(githubId: Long, github: String, message: Option[String], requestedAt: OffsetDateTime)
    derives JsonCodec,
      Schema

/**
 * The person sees the reason.
 */
final case class Refusal(reason: Option[String]) derives JsonCodec, Schema
