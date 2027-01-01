package dev.cheleb.angband.web.organizationrequest

import dev.cheleb.angband.web.admin.GitHubOrganization
import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime
import java.util.UUID

/**
 * A GitHub organization someone asks to onboard
 * (plans/organization-requests.md).
 */
final case class NewOrganizationRequest(owner: String, message: Option[String]) derives JsonCodec, Schema

/**
 * As an admin sees it. `verified`: GitHub said they own the organization.
 */
final case class WaitingOrganization(
  id: UUID,
  owner: String,
  github: String,
  message: Option[String],
  verified: Boolean,
  requestedAt: OffsetDateTime
) derives JsonCodec,
      Schema

/**
 * As its own person sees it: waiting, or refused, perhaps with a reason.
 */
final case class MyOrganizationRequest(
  id: UUID,
  owner: String,
  requestedAt: OffsetDateTime,
  refused: Boolean,
  reason: Option[String]
) derives JsonCodec,
      Schema

/**
 * What someone asked for, and what an admin accepted them to onboard.
 */
final case class MyOnboardings(requests: List[MyOrganizationRequest], accepted: List[GitHubOrganization])
    derives JsonCodec,
      Schema

/**
 * Who may onboard an organization, for an admin who accepts them again.
 */
final case class Onboarder(user: UUID) derives JsonCodec, Schema

/**
 * Why a request wasn't made: in the page's address, as GitHub's answer comes
 * through a redirect.
 */
enum AskFailure(val name: String, val message: String):
  case Expired  extends AskFailure("expired", "That took too long: ask again.")
  case Declined extends AskFailure("declined", "You told GitHub no, so your role couldn't be checked.")
  case NotOwner
      extends AskFailure("not_owner", "GitHub says you aren't an owner of this organization. Ask one of its owners.")
  case WrongAccount
      extends AskFailure("wrong_account", "GitHub answered for another account: sign in there as the one you use here.")
  case Taken       extends AskFailure("taken", "This organization is in Angband already, or someone else asked for it.")
  case Unavailable extends AskFailure("unavailable", "Your role couldn't be checked: try again later.")

object AskFailure:
  val parameter                               = "failed"
  def named(name: String): Option[AskFailure] = values.find(_.name == name)
