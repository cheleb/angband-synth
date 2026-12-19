package dev.cheleb.angband.web.domain.agentprofile

import java.time.OffsetDateTime
import java.util.UUID

/**
 * A profile as an admin saved it: what they want, not what the cluster has
 * (plans/phase-8-api-and-web.md, step 12c). It gives no right: angband-api
 * checks it when it's applied, as the admin applying it. Admins share them: one
 * per name.
 */
final case class SavedProfile(
  name: String,
  settings: Settings,
  savedBy: UUID,
  savedAt: OffsetDateTime,
  changedAt: OffsetDateTime
)

final case class Settings(
  image: Option[String],
  secrets: List[String],
  repositoryScoped: List[String],
  hosts: List[String],
  env: List[EnvVar],
  workspaceSize: Option[String],
  triggers: Boolean
)

final case class EnvVar(name: String, placeholder: String)
