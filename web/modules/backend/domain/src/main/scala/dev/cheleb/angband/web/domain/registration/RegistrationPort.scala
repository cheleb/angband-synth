package dev.cheleb.angband.web.domain.registration

import zio.*

import java.time.OffsetDateTime
import java.util.UUID

trait RegistrationPort:
  /**
   * Adds it. An account that is waiting already keeps its place, with its
   * handle and its message brought up to date; a decided one is left as it is.
   */
  def ask(registration: Registration): Task[Unit]

  def find(githubId: Long): Task[Option[Registration]]

  /**
   * Who is waiting for an admin, the first to ask first.
   */
  def waiting: Task[List[Registration]]

  /**
   * False, and nothing changed, if nobody is waiting under this number: another
   * admin may have decided.
   */
  def decide(githubId: Long, decision: Decision): Task[Boolean]

  /**
   * An account just logged in with GitHub, and isn't an Angband user. Its
   * handle may have changed. An approval left here is out of date: the user it
   * made is gone, so they may ask again.
   */
  def notAUser(githubId: Long, github: String): Task[Unit]

final case class Decision(
  state: RegistrationState,
  at: OffsetDateTime,
  by: UUID,
  reason: Option[String] = None
)
