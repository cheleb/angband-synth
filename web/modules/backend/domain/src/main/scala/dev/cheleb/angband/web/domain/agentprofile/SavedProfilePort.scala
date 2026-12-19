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

  def forget(name: String): Task[Unit]
