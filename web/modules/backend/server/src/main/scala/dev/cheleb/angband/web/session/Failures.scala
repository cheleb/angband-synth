package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.errors.*

object Failures:

  /**
   * angband-api's details are written for people, whoever calls it.
   */
  def toBrowser(failure: ApiFailure): Throwable =
    failure match
      case ApiFailure.NoAnswer(_)      => failure
      case ApiFailure.Refused(problem) =>
        val message = problem.detail.getOrElse(problem.title)
        problem.status match
          case 400       => InvalidException(message)
          case 401       => UnauthorizedException("Your session is over: log in again")
          case 403       => ForbiddenException(message)
          case 404       => NotFoundException(message)
          case 409       => ConflictException(message)
          case 501 | 503 => UnavailableException(message)
          case _         => failure
