package dev.cheleb.angband.web.domain.registration

import java.time.OffsetDateTime
import java.util.UUID

/**
 * Someone who asked to join, known by their GitHub account's number: a handle
 * can change hands. Not an Angband user: that one is created when an admin
 * approves, and from then on angband-api says who they are and what they may do
 * (plans/phase-8-api-and-web.md, decision 29).
 */
final case class Registration(
  githubId: Long,
  github: String,
  message: Option[String],
  state: RegistrationState,
  requestedAt: OffsetDateTime,
  decidedAt: Option[OffsetDateTime] = None,
  decidedBy: Option[UUID] = None,
  reason: Option[String] = None
)

object Registration:
  val maxMessageLength = 500

enum RegistrationState(val name: String):
  case Waiting  extends RegistrationState("waiting")
  case Approved extends RegistrationState("approved")
  case Refused  extends RegistrationState("refused")
