package com.example.maironconsole

import com.example.maironconsole.http.Server
import com.example.maironconsole.service.FlywayService
import io.opentelemetry.api.OpenTelemetry
import io.opentelemetry.instrumentation.runtimetelemetry.RuntimeTelemetry
import sttp.tapir.server.interceptor.metrics.MetricsRequestInterceptor
import sttp.tapir.server.metrics.opentelemetry.OpenTelemetryMetrics
import zio.telemetry.opentelemetry.bootstrap.ZIOpenTelemetryAppDefault
import zio.*
import zio.logging.LogFilter
import zio.logging.slf4j.bridge.Slf4jBridge

object HttpServer extends ZIOpenTelemetryAppDefault("Angband Mairon Console"):

  private val logFilter = LogFilter.LogLevelByNameConfig(
    LogLevel.Info,
    "SLF4J-LOGGER" -> LogLevel.Warning
  )

  override def baseLogLayer: ZLayer[Any, Nothing, Unit] = Slf4jBridge.init(logFilter.toFilter)

  override def run =
    for
      given OpenTelemetry <- ZIO.service[OpenTelemetry]
      _                   <- ZIO.attempt(RuntimeTelemetry.builder(summon[OpenTelemetry]).build()).withFinalizerAuto
      _                   <- FlywayService.runMigrations
      _                   <- Server.start(metricsInterceptor())
    yield ()

  private def metricsInterceptor()(using otel: OpenTelemetry): MetricsRequestInterceptor[Task] =
    OpenTelemetryMetrics.default[Task](otel.meterBuilder("tapir").build()).metricsInterceptor()

end HttpServer
