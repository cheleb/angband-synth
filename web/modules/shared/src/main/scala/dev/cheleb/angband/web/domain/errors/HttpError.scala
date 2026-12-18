package dev.cheleb.angband.web.domain.errors

import sttp.model.StatusCode

final case class HttpError(
  statusCode: StatusCode,
  message: String,
  cause: Throwable
) extends RuntimeException(message, cause)

object HttpError:
  def decode(tuple: (StatusCode, String)): HttpError =
    HttpError(tuple._1, tuple._2, new RuntimeException(tuple._2))

  def encode(error: Throwable): (StatusCode, String) =
    error match
      case UnauthorizedException(msg) => (StatusCode.Unauthorized, msg)
      case ForbiddenException(msg)    => (StatusCode.Forbidden, msg)
      case NotFoundException(msg)     => (StatusCode.NotFound, msg)
      case ConflictException(msg)     => (StatusCode.Conflict, msg)
      case InvalidException(msg)      => (StatusCode.BadRequest, msg)
      case UnavailableException(msg)  => (StatusCode.ServiceUnavailable, msg)
      // Its message isn't for the browser: it can name a host, a table, a query.
      case _ => (StatusCode.InternalServerError, "Internal error")
