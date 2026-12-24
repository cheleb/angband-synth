package dev.cheleb.angband.web.domain.onboarding

import java.time.OffsetDateTime
import java.util.UUID

/**
 * A repository as someone prepared it: what they want, not what runs
 * (plans/phase-8-api-and-web.md, step 10b). It gives no right. angband-api
 * checks everything when they put it up, as them. Once it's up, it goes: what
 * is live is the cluster's alone (plans/drafts-only.md).
 *
 * `startedFrom` are the live settings when they began, to tell when those
 * changed since. None: nothing was live, or it isn't known.
 */
final case class Onboarding(
  id: UUID,
  repository: String,
  settings: Settings,
  addedBy: UUID,
  addedAt: OffsetDateTime,
  changedAt: OffsetDateTime,
  startedFrom: Option[Settings] = None
)

/**
 * `profile` is for the triggers that name none.
 */
final case class Settings(profile: Option[String], triggers: List[Trigger])

/**
 * A label that starts a run. `command` is a list of arguments, never shell
 * text.
 */
final case class Trigger(label: String, command: List[String], profile: Option[String], runAs: String)
