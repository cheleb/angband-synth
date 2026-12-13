package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.domain.errors.InvalidException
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

object Messages:

  /**
   * What someone wrote: None if it's blank, refused if it's too long.
   */
  def tidy(text: Option[String]): IO[InvalidException, Option[String]] =
    val written = text.map(_.trim).filter(_.nonEmpty)
    if written.exists(_.length > Registration.maxMessageLength) then
      ZIO.fail(InvalidException(s"At most ${Registration.maxMessageLength} characters"))
    else ZIO.succeed(written)
