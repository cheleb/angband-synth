package com.example.maironconsole.http

import com.augustnagro.magnum.SqlLogger
import dev.cheleb.ziotapir.server.*
import com.example.maironconsole.auth.*
import com.example.maironconsole.backend.magnum.UserMagnumPersistenceAdapterLive
import com.example.maironconsole.health.HealthController
import com.example.maironconsole.user.*
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

import javax.sql.DataSource

type Deps = UserService & JWTService

/**
 * Register new controllers in `makeControllers`, and the layers they need in
 * `resolvedEndpoints`.
 */
object HttpApi extends Routes[Deps]:

  type STREAMS = ZioStreams

  protected val makeControllers: ZIO[Deps, Nothing, List[BaseController[ZioStreams]]] =
    for
      health <- HealthController.makeZIO
      users  <- UserController.makeZIO
    yield List(
      health,
      users
    )

  def resolvedEndpoints: RIO[DataSource & SqlLogger, List[ServerEndpoint[ZioStreams, Task]]] =
    endpoints.provideSome[DataSource & SqlLogger](
      UserServiceLive.layer,
      JWTServiceLive.configuredLayer,
      UserMagnumPersistenceAdapterLive.layer
    )
