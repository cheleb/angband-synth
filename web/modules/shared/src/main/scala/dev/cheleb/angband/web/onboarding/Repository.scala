package dev.cheleb.angband.web.onboarding

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.util.UUID

/**
 * A repository, as the pages show it: what waits here, what is up in the
 * cluster, or both. What waits goes once it's applied (plans/drafts-only.md).
 */
final case class Repository(repository: String, mine: Boolean, saved: Option[Saved], up: Option[Declared])
    derives JsonCodec,
      Schema:

  def status: Status =
    (saved, up) match
      case (_, None)                                               => Status.Down
      case (None, Some(_))                                         => Status.Up
      case (Some(s), Some(u)) if !u.declaredBy.contains(s.addedBy) => Status.SomeoneElses
      case _                                                       => Status.Changed

  /**
   * What runs isn't what the changes began from: applying them would undo
   * something their author may not have seen.
   */
  def stale: Boolean =
    status == Status.Changed && saved.zip(up).exists((s, u) => !s.startedFrom.exists(_.sameAs(u.settings)))

enum Status:
  /**
   * Saved here, nothing in the cluster.
   */
  case Down

  /**
   * Up, and nothing waits.
   */
  case Up

  /**
   * Up, with changes that wait to be applied.
   */
  case Changed

  /**
   * Saved here, and up: declared by someone else, or by Angband's
   * configuration.
   */
  case SomeoneElses

/**
 * What waits. `addedBy` is their GitHub handle, or their id once they aren't a
 * user. `startedFrom` are the live settings when they began, if any were.
 */
final case class Saved(id: UUID, settings: Settings, addedBy: String, startedFrom: Option[Settings] = None)
    derives JsonCodec,
      Schema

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

/**
 * `startedFrom`: what is up, when these are changes to it.
 */
final case class NewRepository(repository: String, settings: Settings, startedFrom: Option[Settings] = None)
    derives JsonCodec,
      Schema

/**
 * One that is up: by its name, as nothing may be saved for it.
 */
final case class LiveRepository(repository: String) derives JsonCodec, Schema
