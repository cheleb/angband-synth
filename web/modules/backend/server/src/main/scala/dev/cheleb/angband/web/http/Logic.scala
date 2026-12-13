package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.SessionService
import sttp.tapir.*
import sttp.tapir.server.PartialServerEndpoint
import zio.*

/**
 * An error the browser isn't told about (`HttpError` hides it) is logged here.
 */
extension [A](task: Task[A])
  def logged(what: String): Task[A] =
    task.tapErrorCause(cause =>
      cause.failureOption match
        case Some(_: ApplicationException) => ZIO.unit
        case _                             => ZIO.logErrorCause(what, cause)
    )

/**
 * The endpoint, for a browser with a session. Only here is the cookie declared:
 * the pages' scripts can't read it.
 */
extension [I, O](endpoint: PublicEndpoint[I, Throwable, O, Any])
  def withSession(
    sessions: SessionService
  ): PartialServerEndpoint[Option[String], Session, I, Throwable, O, Any, Task] =
    endpoint
      .securityIn(cookie[Option[String]](Cookies.session))
      .serverSecurityLogic[Session, Task](key =>
        ZIO
          .foreach(key)(sessions.find)
          .logged("session")
          .map(_.flatten.toRight(UnauthorizedException("Log in first")))
          .catchAll(error => ZIO.succeed(Left(error)))
      )
