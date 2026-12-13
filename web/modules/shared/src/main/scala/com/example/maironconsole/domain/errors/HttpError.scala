package com.example.maironconsole.domain.errors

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
      case UnauthorizedException(msg)    => (StatusCode.Unauthorized, msg)
      case NotFoundException(msg)        => (StatusCode.NotFound, msg)
      case e: IllegalArgumentException   => (StatusCode.BadRequest, e.getMessage())
      case InvalidCredentialsException() => (StatusCode.Unauthorized, error.getMessage())
      case UserAlreadyExistsException()  => (StatusCode.Conflict, error.getMessage())
      case UserNotFoundException(_)      => (StatusCode.NotFound, error.getMessage())
      case _                             => (StatusCode.InternalServerError, error.getMessage())
