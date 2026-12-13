package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.{BuildInfo, Pages}
import dev.cheleb.angband.web.config.ServerConfig
import sttp.tapir.server.ServerEndpoint
import sttp.tapir.server.interceptor.metrics.MetricsRequestInterceptor
import sttp.tapir.server.ziopentelemetry.ZIOpenTelemetryTracing
import sttp.tapir.*
import sttp.tapir.files.*
import sttp.tapir.server.ziohttp.*
import sttp.tapir.swagger.bundle.SwaggerInterpreter
import zio.*
import zio.telemetry.opentelemetry.tracing.Tracing

import scala.io.Source

/**
 * Gathers the endpoints of all controllers, adds the static files of the
 * bundled client (and Swagger, at /docs, when asked to), then starts zio-http.
 *
 * No CORS: the browser only calls the host its page came from. In development,
 * Vite forwards `/api` here (modules/client/vite.config.js).
 */
object Server:

  private[http] val staticEndpoints: List[ServerEndpoint[Any, Task]] =
    val loader = getClass.getClassLoader
    // Not staticResourceGetServerEndpoint: it answers below the page's path too.
    def index = ZIO.attemptBlockingIO(Source.fromResource("public/index.html", loader).mkString)
    Pages.all.map(page => endpoint.get.in(page).out(htmlBodyUtf8).serverLogicSuccess[Task](_ => index)) :+
      staticResourcesGetServerEndpoint[Task](emptyInput)(loader, "public")

  private def serverOptions(metricsInterceptor: MetricsRequestInterceptor[Task])(using
    tracing: Tracing
  ): ZioHttpServerOptions[Any] =
    ZioHttpServerOptions.customiseInterceptors
      .prependInterceptor(ZIOpenTelemetryTracing(tracing))
      .appendInterceptor(metricsInterceptor)
      .options

  private def serve(options: ZioHttpServerOptions[Any]) =
    for
      config       <- ZIO.service[ServerConfig]
      apiEndpoints <- HttpApi.resolvedEndpoints
      docEndpoints  =
        if config.docs then
          SwaggerInterpreter().fromServerEndpoints[Task](apiEndpoints, "Angband Mairon Console", BuildInfo.version)
        else Nil
      _ <- ZIO.logInfo(s"Starting server on http://localhost:${config.port}")
      _ <- zio.http.Server
             .serve(ZioHttpInterpreter(options).toHttp(apiEndpoints ::: docEndpoints ::: staticEndpoints))
             .provideSomeLayer(zio.http.Server.defaultWith(_.binding("0.0.0.0", config.port)))
    yield ()

  def start(metricsInterceptor: MetricsRequestInterceptor[Task]): RIO[Tracing, Unit] =
    ZIO
      .serviceWithZIO[Tracing](tracing => serve(serverOptions(metricsInterceptor)(using tracing)))
      .provideSome[Tracing](
        ServerConfig.layer
      )
