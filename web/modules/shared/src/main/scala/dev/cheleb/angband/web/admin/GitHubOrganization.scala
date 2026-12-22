package dev.cheleb.angband.web.admin

import sttp.tapir.Schema
import zio.json.JsonCodec

/**
 * A GitHub organization Angband works in, as an admin sees it (step 14e).
 * `state` is angband-api's word (`ready`, `installing`, `checking`, `refused`),
 * kept as text. `managed`: onboarded through Angband, which may remove it; the
 * configuration's organization and those applied by hand stay an operator's.
 * `installUrl`: where to install its App, until it's installed.
 */
final case class GitHubOrganization(
  owner: String,
  managed: Boolean,
  state: String,
  detail: Option[String],
  app: Option[String],
  installationId: Option[String],
  installUrl: Option[String]
) derives JsonCodec,
      Schema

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
