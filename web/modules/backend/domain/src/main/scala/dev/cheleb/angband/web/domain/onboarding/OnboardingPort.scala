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

  def forget(id: UUID): Task[Unit]
