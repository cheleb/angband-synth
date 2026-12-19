package dev.cheleb.angband.web.agentprofile

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * A profile, as the admins' page shows it (plans/phase-8-api-and-web.md, step
 * 12c): what an admin saved here, what is applied in the cluster, or both.
 */
final case class AgentProfile(name: String, saved: Option[Saved], applied: Option[Applied]) derives JsonCodec, Schema:

  def status: Status =
    (saved, applied) match
      case (_, Some(a)) if a.declaredBy.isEmpty                => Status.Configuration
      case (_, None)                                           => Status.Saved
      case (None, Some(_))                                     => Status.Unsaved
      case (Some(s), Some(a)) if s.settings.sameAs(a.settings) => Status.Applied
      case _                                                   => Status.Changed

enum Status:
  /**
   * Saved here, nothing in the cluster.
   */
  case Saved

  case Applied

  /**
   * Applied, with other settings than those saved.
   */
  case Changed

  /**
   * Angband's configuration's: changed there, never here.
   */
  case Configuration

  /**
   * Applied, and not saved here: declared with angband-api directly.
   */
  case Unsaved

/**
 * `savedBy` is their GitHub handle, or their id once they aren't a user.
 */
final case class Saved(settings: ProfileSettings, savedBy: String, changedAt: OffsetDateTime) derives JsonCodec, Schema

/**
 * In the cluster. `declaredBy` is absent for one from Angband's configuration.
 * `image` and `workspaceSize` are what agents get: the cluster's defaults when
 * it names none.
 */
final case class Applied(settings: ProfileSettings, declaredBy: Option[String]) derives JsonCodec, Schema

/**
 * What an agent started with the profile may use and reach. `image` and
 * `workspaceSize`: the cluster's defaults when absent.
 */
final case class ProfileSettings(
  image: Option[String],
  secrets: List[String],
  repositoryScoped: List[String],
  hosts: List[String],
  env: List[EnvVar],
  workspaceSize: Option[String],
  triggers: Boolean
) derives JsonCodec,
      Schema:

  /**
   * As applied: what this leaves to the cluster's defaults is the cluster's
   * choice. Lists are sets.
   */
  def sameAs(applied: ProfileSettings): Boolean =
    image.forall(applied.image.contains) && workspaceSize.forall(applied.workspaceSize.contains) &&
      secrets.toSet == applied.secrets.toSet && repositoryScoped.toSet == applied.repositoryScoped.toSet &&
      hosts.toSet == applied.hosts.toSet && env.toSet == applied.env.toSet && triggers == applied.triggers

object ProfileSettings:
  val empty: ProfileSettings = ProfileSettings(None, Nil, Nil, Nil, Nil, None, false)

final case class EnvVar(name: String, placeholder: String) derives JsonCodec, Schema

final case class NewAgentProfile(name: String, settings: ProfileSettings) derives JsonCodec, Schema

/**
 * What a profile may choose from: the cluster's providers' hosts, and the
 * catalog's secrets when angband-api can read them.
 */
final case class Boundary(hosts: List[String], secrets: Option[List[String]]) derives JsonCodec, Schema
