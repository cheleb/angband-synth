package dev.cheleb.angband.web.domain.organizationrequest

import java.time.OffsetDateTime
import java.util.UUID

/**
 * A user asks to onboard a GitHub organization they own
 * (plans/organization-requests.md). It gives no right: once an admin accepts,
 * it goes, and angband-api has the approval. `verified`: GitHub said they own
 * it; otherwise the organization doesn't let GitHub say.
 */
final case class OrganizationRequest(
  id: UUID,
  owner: String,
  askedBy: UUID,
  github: String,
  message: Option[String],
  verified: Boolean,
  requestedAt: OffsetDateTime,
  refusedAt: Option[OffsetDateTime] = None,
  refusedBy: Option[UUID] = None,
  reason: Option[String] = None
):
  def waits: Boolean = refusedAt.isEmpty
