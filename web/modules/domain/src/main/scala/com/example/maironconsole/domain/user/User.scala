package com.example.maironconsole.domain.user

import java.time.OffsetDateTime
import java.util.UUID

final case class User(
  id: User.Id,
  firstname: String,
  lastname: String,
  email: String,
  hashedPassword: String,
  creationDate: OffsetDateTime
)

object User:
  opaque type Id <: UUID = UUID
  object Id:
    def apply(uuid: UUID): Id = uuid

final case class NewUser(
  firstname: String,
  lastname: String,
  email: String,
  hashedPassword: String,
  creationDate: OffsetDateTime
)

/**
 * The authenticated principal, extracted from a JWT.
 */
final case class UserID(id: User.Id, email: String)
