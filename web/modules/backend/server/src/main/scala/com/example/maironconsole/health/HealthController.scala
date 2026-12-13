package com.example.maironconsole.health

import dev.cheleb.ziotapir.server.BaseController
import com.example.maironconsole.http.endpoints.HealthEndpoint
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

class HealthController private extends BaseController[ZioStreams]:

  private val health: ServerEndpoint[Any, Task] =
    HealthEndpoint.health.serverLogicSuccess[Task](_ => ZIO.succeed("OK"))

  override val routes: List[ServerEndpoint[Any, Task]] = List(health)

object HealthController:
  def makeZIO: UIO[HealthController] = ZIO.succeed(new HealthController)
