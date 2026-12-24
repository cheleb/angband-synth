package dev.cheleb.angband.web.domain.onboarding

import zio.*

import java.time.OffsetDateTime
import java.util.UUID

trait OnboardingPort:
  /**
   * False, and nothing changed, if they have this repository already, however
   * it's spelled. Someone else may have it too.
   */
  def add(onboarding: Onboarding): Task[Boolean]

  def find(id: UUID): Task[Option[Onboarding]]

  /**
   * Theirs, or everyone's for None, by repository.
   */
  def list(addedBy: Option[UUID]): Task[List[Onboarding]]

  /**
   * False if it's gone.
   */
  def change(id: UUID, settings: Settings, at: OffsetDateTime): Task[Boolean]

  /**
   * What they began from is now this.
   */
  def startFrom(id: UUID, live: Settings): Task[Unit]

  /**
   * Whatever happens at the same time, they have a row for this repository
   * after it: theirs as it is, or this one. Its `changedAt` is this one's, so
   * that a `forgetUnchanged` decided before does nothing.
   */
  def keep(onboarding: Onboarding): Task[Unit]

  def forget(id: UUID): Task[Unit]

  /**
   * False, and nothing changed, if it's gone, or not as it was then.
   */
  def forgetUnchanged(id: UUID, since: OffsetDateTime): Task[Boolean]
