package dev.cheleb.angband.web.domain.agentprofile

import zio.*

import java.time.OffsetDateTime
import java.util.UUID

trait SavedProfilePort:
  /**
   * False, and nothing changed, if this name is saved already.
   */
  def add(profile: SavedProfile): Task[Boolean]

  def find(name: String): Task[Option[SavedProfile]]

  /**
   * By name.
   */
  def list: Task[List[SavedProfile]]

  /**
   * False if it's gone. Who changed it last is who saved it.
   */
  def change(name: String, settings: Settings, by: UUID, at: OffsetDateTime): Task[Boolean]

  /**
   * What they began from is now this.
   */
  def startFrom(name: String, live: Settings): Task[Unit]

  /**
   * Whatever happens at the same time, this name has a row after it: the one
   * there as it is, or this one. Its `changedAt` is this one's, so that a
   * `forgetUnchanged` decided before does nothing.
   */
  def keep(profile: SavedProfile): Task[Unit]

  def forget(name: String): Task[Unit]

  /**
   * False, and nothing changed, if it's gone, or not as it was then.
   */
  def forgetUnchanged(name: String, since: OffsetDateTime): Task[Boolean]
