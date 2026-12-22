package dev.cheleb.angband.web.admin

import sttp.tapir.Schema
import zio.json.JsonCodec

/**
 * A GitHub organization Angband works in, as an admin sees it (step 14e).
 * `state` is angband-api's word (`ready`, `installing`, `checking`, `refused`),
 * kept as text. `managed`: onboarded through Angband, which may remove it; the
 * configuration's organization and those applied by hand stay an operator's.
 * `installUrl`: where to install its App, until it's installed. `anthropic`:
 * where its Claude access (`federated`) comes from (step 16c).
 */
final case class GitHubOrganization(
  owner: String,
  managed: Boolean,
  state: String,
  detail: Option[String],
  app: Option[String],
  installationId: Option[String],
  installUrl: Option[String],
  anthropic: Option[AnthropicLink] = None
) derives JsonCodec,
      Schema

/**
 * An organization's link to an Anthropic organization, as angband-api says it:
 * `configuration` (the configuration's own organization, with its own), `none`,
 * or the linked one's state (`ready`, `checking`, `refused`, `missing`).
 */
final case class AnthropicLink(name: Option[String], state: String, detail: Option[String]) derives JsonCodec, Schema

/**
 * An Anthropic organization an organization may be linked to: its name, never
 * its IDs. `ready`: it trusts this cluster.
 */
final case class AnthropicOrganization(name: String, state: String, detail: Option[String]) derives JsonCodec, Schema

/**
 * The Anthropic organization an admin links an organization to; none unlinks.
 */
final case class AnthropicChoice(name: Option[String]) derives JsonCodec, Schema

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
   * An Anthropic organization's name: a DNS label, as angband-api takes it.
   */
  val anthropicName = "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$".r
