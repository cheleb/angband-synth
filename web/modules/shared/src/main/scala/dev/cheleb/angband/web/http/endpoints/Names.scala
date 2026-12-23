package dev.cheleb.angband.web.http.endpoints

import sttp.tapir.*

object Names:

  /**
   * An agent's or a run's name: `Name`, in `api/openapi.yaml`. It goes into a
   * path of angband-api's.
   */
  def in(capture: String): EndpointInput.PathCapture[String] = path[String](capture)
    .validate(Validator.pattern[String]("[a-z0-9]([-a-z0-9]*[a-z0-9])?").and(Validator.maxLength(50)))
