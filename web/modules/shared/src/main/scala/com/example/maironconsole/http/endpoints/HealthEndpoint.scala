package com.example.maironconsole.http.endpoints

import com.example.maironconsole.BaseEndpoint
import sttp.tapir.*

object HealthEndpoint extends BaseEndpoint:

  val health: PublicEndpoint[Unit, Throwable, String, Any] = baseEndpoint
    .tag("health")
    .name("health")
    .get
    .in("health")
    .out(stringBody)
    .description("Health check")
