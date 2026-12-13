package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.health.HealthController
import dev.cheleb.ziotapir.server.*
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

type Deps = Any

/**
 * Register new controllers in `makeControllers`, and the layers they need in
 * `resolvedEndpoints`.
 */
object HttpApi extends Routes[Deps]:

  type STREAMS = ZioStreams

  protected val makeControllers: ZIO[Deps, Nothing, List[BaseController[ZioStreams]]] =
    for health <- HealthController.makeZIO
    yield List(health)

  def resolvedEndpoints: Task[List[ServerEndpoint[ZioStreams, Task]]] = endpoints
