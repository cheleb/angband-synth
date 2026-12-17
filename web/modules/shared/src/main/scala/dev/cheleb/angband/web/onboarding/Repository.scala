package dev.cheleb.angband.web.onboarding

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.util.UUID

/**
 * A repository, as the pages show it: what someone saved here, what is up in
 * the cluster, or both.
 */
final case class Repository(repository: String, mine: Boolean, saved: Option[Saved], up: Option[Declared])
    derives JsonCodec,
      Schema:

  def status: Status =
    (saved, up) match
      case (_, None)                                               => Status.Down
      case (None, Some(_))                                         => Status.Unsaved
      case (Some(s), Some(u)) if !u.declaredBy.contains(s.addedBy) => Status.SomeoneElses
      case (Some(s), Some(u)) if u.settings.sameAs(s.settings)     => Status.Up
      case _                                                       => Status.Changed

enum Status:
  case Down, Up

  /**
   * Up, with other settings than those saved.
   */
  case Changed

  /**
   * Up, declared by someone else, or by Angband's configuration.
   */
  case SomeoneElses

  /**
   * Up, and not saved here: declared with the command line, for instance.
   */
  case Unsaved

/**
 * `addedBy` is their GitHub handle, or their id once they aren't a user.
 */
final case class Saved(id: UUID, settings: Settings, addedBy: String) derives JsonCodec, Schema

/**
 * What runs. `declaredBy` is absent for one that comes from Angband's
 * configuration. `state` is angband-api's word, kept as text: it may add some.
 * `running` are the issues whose run is going: it can't go down meanwhile.
 */
final case class Declared(
  settings: Settings,
  declaredBy: Option[String],
  state: String,
  detail: Option[String],
  running: List[Int]
) derives JsonCodec,
      Schema

/**
 * `profile` is for the triggers that name none.
 */
final case class Settings(profile: Option[String], triggers: List[Trigger]) derives JsonCodec, Schema:
  /**
   * The triggers' order means nothing.
   */
  def sameAs(other: Settings): Boolean =
    profile == other.profile && triggers.sortBy(_.label) == other.triggers.sortBy(_.label)

final case class Trigger(label: String, command: List[String], profile: Option[String], runAs: String)
    derives JsonCodec,
      Schema

/**
 * Whose access a trigger's runs have: `TriggerRunAs`, in `api/openapi.yaml`.
 */
object RunAs:
  val labeller            = "labeller"
  val federated           = "federated"
  val labellerOrFederated = "labeller-or-federated"
  val all: List[String]   = List(labeller, federated, labellerOrFederated)

final case class NewRepository(repository: String, settings: Settings) derives JsonCodec, Schema
