package com.example.maironconsole.http

import com.augustnagro.magnum.ziomagnum.Slf4jMagnumLogger
import com.example.maironconsole.config.ServerConfig
import com.example.maironconsole.repository.datasourceLayer
import sttp.tapir.server.interceptor.metrics.MetricsRequestInterceptor
import sttp.tapir.server.ziopentelemetry.ZIOpenTelemetryTracing
import sttp.tapir.*
import sttp.tapir.files.*
import sttp.tapir.server.interceptor.cors.CORSInterceptor
import sttp.tapir.server.ziohttp.*
import sttp.tapir.swagger.bundle.SwaggerInterpreter
import zio.*
import zio.telemetry.opentelemetry.tracing.Tracing

/**
 * Gathers the endpoints of all controllers, adds Swagger (/docs) and the static
 * files of the bundled client, then starts zio-http.
 */
object Server:

  private val staticEndpoints =
    staticResourcesGetServerEndpoint[Task](emptyInput)(getClass.getClassLoader, "public") :: Nil

  private def serverOptions(metricsInterceptor: MetricsRequestInterceptor[Task])(using
    tracing: Tracing
  ): ZioHttpServerOptions[Any] =
    ZioHttpServerOptions.customiseInterceptors
      .prependInterceptor(ZIOpenTelemetryTracing(tracing))
      .appendInterceptor(CORSInterceptor.default)
      .appendInterceptor(metricsInterceptor)
      .options

  private def serve(options: ZioHttpServerOptions[Any]) =
    for
      config       <- ZIO.service[ServerConfig]
      apiEndpoints <- HttpApi.resolvedEndpoints
      docEndpoints  = SwaggerInterpreter().fromServerEndpoints[Task](apiEndpoints, "Angband Mairon Console", "1.0.0")
      _            <- ZIO.logInfo(s"Starting server on http://localhost:${config.port} (API docs: /docs)")
      _            <- zio.http.Server
             .serve(ZioHttpInterpreter(options).toHttp(apiEndpoints ::: docEndpoints ::: staticEndpoints))
             .provideSomeLayer(zio.http.Server.defaultWith(_.binding("0.0.0.0", config.port)))
    yield ()

  def start(metricsInterceptor: MetricsRequestInterceptor[Task]): RIO[Tracing, Unit] =
    ZIO
      .serviceWithZIO[Tracing](tracing => serve(serverOptions(metricsInterceptor)(using tracing)))
      .provideSome[Tracing](
        ServerConfig.layer,
        datasourceLayer,
        Slf4jMagnumLogger.live()
      )
