package dev.cheleb.angband.web.domain.organizationrequest

import zio.*

import java.time.OffsetDateTime
import java.util.UUID

trait OrganizationRequestPort:
  /**
   * Adds it. Their own earlier one for this organization, refused or not, gives
   * it its place. False, and nothing changed, when someone else waits for this
   * organization.
   */
  def ask(request: OrganizationRequest): Task[Boolean]

  def find(id: UUID): Task[Option[OrganizationRequest]]

  /**
   * Who waits for this organization.
   */
  def waitingFor(owner: String): Task[Option[OrganizationRequest]]

  /**
   * All that wait for an admin, the first to ask first.
   */
  def waiting: Task[List[OrganizationRequest]]

  /**
   * Theirs, waiting or refused.
   */
  def of(askedBy: UUID): Task[List[OrganizationRequest]]

  /**
   * False, and nothing changed, if it doesn't wait: another admin may have
   * answered.
   */
  def refuse(id: UUID, at: OffsetDateTime, by: UUID, reason: Option[String]): Task[Boolean]

  /**
   * It was accepted: it goes. False if it doesn't wait.
   */
  def accepted(id: UUID): Task[Boolean]

  /**
   * Its own person takes it back, or has read the refusal. False if it isn't
   * theirs.
   */
  def forget(id: UUID, askedBy: UUID): Task[Boolean]
