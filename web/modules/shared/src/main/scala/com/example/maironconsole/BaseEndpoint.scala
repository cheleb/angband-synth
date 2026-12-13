package com.example.maironconsole

import com.example.maironconsole.domain.errors.HttpError
import sttp.tapir.*

/**
 * Every API endpoint starts from here: `/api` prefix and exceptions mapped to
 * HTTP status codes (see [[HttpError]]).
 */
trait BaseEndpoint:
  val baseEndpoint: Endpoint[Unit, Unit, Throwable, Unit, Any] = endpoint
    .errorOut(statusCode.and(plainBody[String]))
    .mapErrorOut[Throwable](HttpError.decode)(HttpError.encode)
    .prependIn("api")

  val baseSecuredEndpoint: Endpoint[String, Unit, Throwable, Unit, Any] =
    baseEndpoint
      .securityIn(auth.bearer[String]())
