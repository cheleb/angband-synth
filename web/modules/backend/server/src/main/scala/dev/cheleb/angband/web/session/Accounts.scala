package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.angbandapi.{AngbandClient, ApiFailure, User}
import dev.cheleb.angband.web.domain.errors.{ForbiddenException, InvalidException}
import dev.cheleb.angband.web.domain.registration.*
import dev.cheleb.angband.web.domain.session.Session
import zio.*

object Accounts:

  def ofStranger(who: Session.OfStranger, registration: Option[Registration]): Account =
    registration match
      case None    => Account(who.github, Standing.Stranger)
      case Some(r) =>
        val standing = r.state match
          case RegistrationState.Waiting  => Standing.Waiting
          case RegistrationState.Approved => Standing.Approved
          case RegistrationState.Refused  => Standing.Refused
        Account(who.github, standing, askedAt = Some(r.requestedAt), reason = r.reason)

  /**
   * Only a user has a token to call angband-api with.
   */
  def user(session: Session): IO[ForbiddenException, Session.OfUser] =
    session match
      case user: Session.OfUser  => ZIO.succeed(user)
      case _: Session.OfStranger => ZIO.fail(ForbiddenException("You aren't a user"))

object Admins:

  /**
   * Everyone, for an admin; None for anyone else. angband-api has no other way
   * to say who is one: the users' list is an admin's.
   */
  def users(angband: AngbandClient, who: Session.OfUser): UIO[Option[List[User]]] =
    angband.users(who.token.value).asSome.catchAll {
      case ApiFailure.Refused(problem) if problem.status == 403 => ZIO.none
      case failure                                              => ZIO.logWarning(s"is it an admin? ${failure.getMessage}").as(None)
    }

object Messages:

  /**
   * What someone wrote: None if it's blank, refused if it's too long.
   */
  def tidy(text: Option[String]): IO[InvalidException, Option[String]] =
    val written = text.map(_.trim).filter(_.nonEmpty)
    if written.exists(_.length > Registration.maxMessageLength) then
      ZIO.fail(InvalidException(s"At most ${Registration.maxMessageLength} characters"))
    else ZIO.succeed(written)
