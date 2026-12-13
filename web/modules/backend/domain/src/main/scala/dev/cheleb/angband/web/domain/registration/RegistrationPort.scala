package dev.cheleb.angband.web.domain.registration

import zio.*

trait RegistrationPort:
  /**
   * Fails if the account is registered already.
   */
  def add(registration: Registration): Task[Unit]
  def find(githubId: Long): Task[Option[Registration]]
