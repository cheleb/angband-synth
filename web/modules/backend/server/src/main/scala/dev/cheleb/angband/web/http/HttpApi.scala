package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.health.HealthController
import dev.cheleb.angband.web.registration.*
import dev.cheleb.angband.web.session.*
import dev.cheleb.ziotapir.server.*
import sttp.capabilities.zio.ZioStreams
import zio.*

type Deps = SessionService & RegistrationService

/**
 * Register new controllers in `makeControllers`. `Server.start` provides what
 * they need, for as long as the server runs.
 */
object HttpApi extends Routes[Deps]:

  type STREAMS = ZioStreams

  protected val makeControllers: ZIO[Deps, Nothing, List[BaseController[ZioStreams]]] =
    for
      health       <- HealthController.makeZIO
      session      <- SessionController.makeZIO
      registration <- RegistrationController.makeZIO
    yield List(health, session, registration)
