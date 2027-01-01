package dev.cheleb.angband.web.admin

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime
import java.util.UUID

/**
 * A GitHub organization Angband works in, as an admin sees it (step 14e).
 * `state` is angband-api's word (`ready`, `installing`, `checking`, `refused`),
 * kept as text. `managed`: onboarded through Angband, which may remove it; the
 * old catalog's own installation and those applied by hand stay an operator's.
 * `installUrl`: where to install its App, until it's installed. `anthropic`:
 * where its Claude access (`federated`) comes from (step 16c); `google`: its
 * Gemini access (step 18e). `onboarder`: the user an admin accepted to onboard
 * it: `approved` until `expiresAt`, when they must have made its App, then
 * `expired` (plans/organization-requests.md).
 */
final case class GitHubOrganization(
  owner: String,
  managed: Boolean,
  state: String,
  detail: Option[String],
  app: Option[String],
  installationId: Option[String],
  installUrl: Option[String],
  anthropic: Option[AnthropicLink] = None,
  google: Option[GoogleLink] = None,
  onboarder: Option[UUID] = None,
  expiresAt: Option[OffsetDateTime] = None
) derives JsonCodec,
      Schema

/**
 * An organization's link to an Anthropic organization, as angband-api says it:
 * `none`, or the linked one's state (`ready`, `checking`, `refused`,
 * `missing`). Absent for an old catalog's own installation (step 17).
 */
final case class AnthropicLink(name: Option[String], state: String, detail: Option[String]) derives JsonCodec, Schema

/**
 * An Anthropic organization an organization may be linked to: its name, never
 * its IDs. `ready`: it trusts this cluster. `managed`: added here, so an admin
 * may remove it once `linkedBy` is empty (step 17e).
 */
final case class AnthropicOrganization(
  name: String,
  state: String,
  detail: Option[String],
  managed: Boolean = false,
  linkedBy: List[String] = Nil
) derives JsonCodec,
      Schema

/**
 * An Anthropic organization an admin adds (step 17e): Angband's name for it,
 * and its IDs from its Anthropic Console, where its admins set up a federation
 * rule that trusts this cluster. Sent once, never shown again.
 */
final case class AnthropicNew(
  name: String,
  organizationId: String,
  federationRuleId: String,
  workspaceId: Option[String] = None,
  serviceAccountId: Option[String] = None
) derives JsonCodec,
      Schema

object AnthropicNew:
  val organizationId = "^[A-Za-z0-9-]{1,64}$".r
  val federationRule = "^fdrl_[A-Za-z0-9]{8,59}$".r
  val workspace      = "^wrkspc_[A-Za-z0-9]{8,57}$".r
  val serviceAccount = "^svac_[A-Za-z0-9]{8,59}$".r

  /** What's wrong with it, as angband-api would say; None when nothing. */
  def problem(a: AnthropicNew): Option[String] =
    if !GitHubOrganization.linkName.matches(a.name) then
      Some("a name: lower-case letters, digits and -, as a DNS label")
    else if !organizationId.matches(a.organizationId) then Some("the organization's ID, from its Anthropic Console")
    else if !federationRule.matches(a.federationRuleId) then Some("its federation rule's ID, fdrl_…")
    else if a.workspaceId.exists(w => !workspace.matches(w)) then Some("a workspace ID is wrkspc_…, or none")
    else if a.serviceAccountId.exists(w => !serviceAccount.matches(w)) then
      Some("a service account ID is svac_…, or none")
    else None

/**
 * The Anthropic organization an admin links an organization to; none unlinks.
 */
final case class AnthropicChoice(name: Option[String]) derives JsonCodec, Schema

/**
 * An organization's link to a Google Cloud project: as `AnthropicLink`.
 */
final case class GoogleLink(name: Option[String], state: String, detail: Option[String]) derives JsonCodec, Schema

/**
 * A Google Cloud project an organization may be linked to (step 18e): Angband's
 * name for it, never its IDs. `ready`: its workload identity pool trusts this
 * cluster. `managed` and `linkedBy`: as `AnthropicOrganization`'s.
 */
final case class GoogleProject(
  name: String,
  state: String,
  detail: Option[String],
  managed: Boolean = false,
  linkedBy: List[String] = Nil
) derives JsonCodec,
      Schema

/**
 * A Google Cloud project an admin adds: Angband's name for it, and its IDs,
 * from the Google Cloud console. Sent once, never shown again.
 */
final case class GoogleNew(name: String, projectId: String, projectNumber: String, pool: String, provider: String)
    derives JsonCodec,
      Schema

object GoogleNew:
  val projectId     = "^[a-z][a-z0-9-]{4,28}[a-z0-9]$".r
  val projectNumber = "^[0-9]{6,20}$".r
  val pool          = "^[a-z0-9-]{4,32}$".r

  /** What's wrong with it, as angband-api would say; None when nothing. */
  def problem(p: GoogleNew): Option[String] =
    if !GitHubOrganization.linkName.matches(p.name) then
      Some("a name: lower-case letters, digits and -, as a DNS label")
    else if !projectId.matches(p.projectId) then Some("the project's ID")
    else if !projectNumber.matches(p.projectNumber) then Some("the project's number, digits only")
    else if !pool.matches(p.pool) then Some("its workload identity pool's ID")
    else if !pool.matches(p.provider) then Some("the pool's provider's ID")
    else None

/**
 * The Google Cloud project an admin links an organization to; none unlinks.
 */
final case class GoogleChoice(name: Option[String]) derives JsonCodec, Schema

/**
 * GitHub's one-time code for the App, and the state it came back with.
 */
final case class GitHubCode(code: String, state: String) derives JsonCodec, Schema:
  override def toString: String = "GitHubCode(<hidden>)"

/**
 * Where GitHub installed the App.
 */
final case class GitHubInstallation(installationId: String) derives JsonCodec, Schema

object GitHubOrganization:
  /**
   * An installation's ID, as GitHub gives it.
   */
  val installationId = "^[0-9]{1,20}$".r

  /**
   * The App's name on GitHub, if the admin chooses one: angband-api takes 34
   * characters at most.
   */
  val appNameMax = 34

  /**
   * Angband's name for an Anthropic organization or a Google Cloud project: a
   * DNS label, as angband-api takes it.
   */
  val linkName = "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$".r
