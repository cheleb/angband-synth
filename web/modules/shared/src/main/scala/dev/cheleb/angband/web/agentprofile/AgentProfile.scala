package dev.cheleb.angband.web.agentprofile

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * A profile, as the admins' page shows it: what waits here, what is applied in
 * the cluster, or both. What waits goes once it's applied
 * (plans/drafts-only.md).
 */
final case class AgentProfile(name: String, saved: Option[Saved], applied: Option[Applied]) derives JsonCodec, Schema:

  def status: Status =
    (saved, applied) match
      case (_, Some(a)) if a.declaredBy.isEmpty => Status.Configuration
      case (_, None)                            => Status.Saved
      case (None, Some(_))                      => Status.Applied
      case _                                    => Status.Changed

  /**
   * What is applied isn't what the changes began from: applying them would undo
   * something their author may not have seen.
   */
  def stale: Boolean =
    status == Status.Changed && saved.zip(applied).exists((s, a) => !s.startedFrom.exists(_.sameAs(a.settings)))

enum Status:
  /**
   * Saved here, nothing in the cluster.
   */
  case Saved

  /**
   * In the cluster, and nothing waits.
   */
  case Applied

  /**
   * In the cluster, with changes that wait to be applied.
   */
  case Changed

  /**
   * Angband's configuration's: changed there, never here.
   */
  case Configuration

/**
 * What waits. `savedBy` is their GitHub handle, or their id once they aren't a
 * user. `startedFrom` are the live settings when they began, if any were.
 */
final case class Saved(
  settings: ProfileSettings,
  savedBy: String,
  changedAt: OffsetDateTime,
  startedFrom: Option[ProfileSettings] = None
) derives JsonCodec,
      Schema

/**
 * In the cluster. `declaredBy` is absent for one from Angband's configuration.
 * `harness` (absent: angband-api is too old to say), `image` and
 * `workspaceSize` are what agents get; `settings` has them only when the
 * profile sets them, not when they're the cluster's defaults.
 *
 * `exact` is false when angband-api is too old to tell the two apart: such
 * settings aren't to be copied, or the defaults of today would stay.
 */
final case class Applied(
  settings: ProfileSettings,
  declaredBy: Option[String],
  image: String,
  workspaceSize: String,
  exact: Boolean,
  harness: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * What an agent started with the profile may use and reach. `harness`, `image`
 * and `workspaceSize`: the cluster's defaults when absent.
 */
final case class ProfileSettings(
  image: Option[String],
  secrets: List[String],
  repositoryScoped: List[String],
  hosts: List[String],
  env: List[EnvVar],
  workspaceSize: Option[String],
  triggers: Boolean,
  harness: Option[String] = None
) derives JsonCodec,
      Schema:

  /**
   * Lists are sets.
   */
  def sameAs(other: ProfileSettings): Boolean =
    image == other.image && workspaceSize == other.workspaceSize && triggers == other.triggers &&
      harness == other.harness &&
      secrets.toSet == other.secrets.toSet && repositoryScoped.toSet == other.repositoryScoped.toSet &&
      hosts.toSet == other.hosts.toSet && env.toSet == other.env.toSet

object ProfileSettings:
  val empty: ProfileSettings = ProfileSettings(None, Nil, Nil, Nil, Nil, None, false)

final case class EnvVar(name: String, placeholder: String) derives JsonCodec, Schema

/**
 * `startedFrom`: what is applied, when these are changes to it.
 */
final case class NewAgentProfile(name: String, settings: ProfileSettings, startedFrom: Option[ProfileSettings] = None)
    derives JsonCodec,
      Schema

/**
 * What a profile may choose from: the cluster's providers' hosts, the catalog's
 * secrets when angband-api can read them, and the harnesses when it isn't too
 * old to say.
 */
final case class Boundary(
  hosts: List[String],
  secrets: Option[List[String]],
  harnesses: Option[List[Harness]] = None
) derives JsonCodec,
      Schema

/**
 * A coding agent. `default`: a profile's that names none. `credentials`: the
 * providers it uses.
 */
final case class Harness(name: String, default: Boolean, credentials: List[String]) derives JsonCodec, Schema
