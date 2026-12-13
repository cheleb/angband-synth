package dev.cheleb.angband.web

import dev.cheleb.angband.web.domain.errors.HttpError
import sttp.tapir.*

/**
 * Every API endpoint starts from here: `/api` prefix and exceptions mapped to
 * HTTP status codes (see [[HttpError]]).
 *
 * No security input here, even for the endpoints that need a session: the
 * session is a cookie that scripts can't read, so the browser sends it by
 * itself and only the server declares it (`securityIn(cookie(...))` in the
 * controller).
 */
trait BaseEndpoint:
  val baseEndpoint: Endpoint[Unit, Unit, Throwable, Unit, Any] = endpoint
    .errorOut(statusCode.and(plainBody[String]))
    .mapErrorOut[Throwable](HttpError.decode)(HttpError.encode)
    .prependIn("api")
