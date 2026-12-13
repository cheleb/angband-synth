package com.example.maironconsole.app

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import com.example.maironconsole.http.endpoints.HealthEndpoint

/**
 * Live server status, checked when mounted.
 */
object ServerStatus:

  def apply(): HtmlElement =
    val healthBus = EventBus[String]()
    val errorBus  = EventBus[Throwable]()
    val status    = EventStream
      .merge(healthBus.events.mapTo("online"), errorBus.events.mapTo("unreachable"))
      .toSignal("checking")
    span(
      cls := "server-status",
      cls <-- status,
      child.text <-- status,
      onMountCallback(_ => HealthEndpoint.health(()).emit(healthBus, errorBus))
    )
