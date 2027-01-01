package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.{BuildInfo, Pages}
import com.augustnagro.magnum.ziomagnum.Slf4jMagnumLogger
import dev.cheleb.angband.web.agent.StartServiceLive
import dev.cheleb.angband.web.angbandapi.{AngbandClient, AngbandClientLive}
import dev.cheleb.angband.web.agentprofile.AgentProfileServiceLive
import dev.cheleb.angband.web.backend.magnum.{
  OnboardingMagnumAdapter,
  OrganizationRequestMagnumAdapter,
  RegistrationMagnumAdapter,
  SavedProfileMagnumAdapter
}
import dev.cheleb.angband.web.config.{AngbandConfig, DatabaseConfig, ServerConfig}
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.onboarding.OnboardingServiceLive
import dev.cheleb.angband.web.organizationrequest.OrganizationRequestServiceLive
import dev.cheleb.angband.web.registration.RegistrationServiceLive
import dev.cheleb.angband.web.repository.dataSource
import dev.cheleb.angband.web.session.{SessionService, SessionServiceLive}
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import sttp.tapir.server.interceptor.metrics.MetricsRequestInterceptor
import sttp.tapir.server.ziopentelemetry.ZIOpenTelemetryTracing
import sttp.tapir.*
import sttp.tapir.files.*
import sttp.tapir.server.ziohttp.*
import sttp.tapir.swagger.bundle.SwaggerInterpreter
import zio.*
import zio.http.{Response, Routes}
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
    Pages.all.map(page => endpoint.get.in(page).out(htmlBodyUtf8).serverLogicSuccess[Task](_ => index)) ++
      Pages.lists.map(list =>
        endpoint.get.in(list / path[String]("name")).out(htmlBodyUtf8).serverLogicSuccess[Task](_ => index)
      ) :+
      staticResourcesGetServerEndpoint[Task](emptyInput)(loader, "public")

  private def serverOptions(metricsInterceptor: MetricsRequestInterceptor[Task])(using
    tracing: Tracing
  ): ZioHttpServerOptions[Any] =
    ZioHttpServerOptions.customiseInterceptors
      .prependInterceptor(ZIOpenTelemetryTracing(tracing))
      .appendInterceptor(metricsInterceptor)
      .options

  /**
   * The API's endpoints and the pages, with what guards them.
   */
  private[http] def routes(
    config: ServerConfig,
    api: List[ServerEndpoint[ZioStreams, Task]],
    options: ZioHttpServerOptions[Any] = ZioHttpServerOptions.default,
    terminal: Routes[Any, Response] = Routes.empty
  ): Routes[Any, Response] =
    val interpreter = ZioHttpInterpreter(options)
    val docs        =
      if config.docs then
        SwaggerInterpreter().fromServerEndpoints[Task](api, "Angband Mairon Console", BuildInfo.version)
      else Nil
    (interpreter.toHttp(api) @@ Guard.neverStored @@ Guard.contentPolicy ++
      interpreter.toHttp(docs) ++ // its page has scripts of its own
      interpreter.toHttp(staticEndpoints) @@ Guard.contentPolicy ++
      terminal) @@ // its page has its own policy; its WebSocket checks where it comes from (and onboard's page too)
      Guard.sameOrigin(config.origin) @@ Guard.headers

  private def serve(options: ZioHttpServerOptions[Any]) =
    for
      config   <- ZIO.service[ServerConfig]
      api      <- HttpApi.endpoints
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
      terminal  = Terminal.routes(config.origin, sessions, angband) ++ Onboard.routes(config.origin, sessions, angband)
      _        <- ZIO.logInfo(s"Starting server on http://localhost:${config.port}")
      _        <- zio.http.Server
             .serve(routes(config, api, options, terminal))
             .provideSomeLayer(zio.http.Server.defaultWith(_.binding("0.0.0.0", config.port)))
    yield ()

  def start(metricsInterceptor: MetricsRequestInterceptor[Task]): RIO[Tracing, Unit] =
    ZIO
      .serviceWithZIO[Tracing](tracing => serve(serverOptions(metricsInterceptor)(using tracing)))
      .provideSome[Tracing](
        ServerConfig.layer,
        AngbandConfig.clientLayer,
        AngbandClientLive.layer,
        DatabaseConfig.layer,
        dataSource,
        Slf4jMagnumLogger.live(),
        RegistrationMagnumAdapter.layer,
        OnboardingMagnumAdapter.layer,
        SavedProfileMagnumAdapter.layer,
        OrganizationRequestMagnumAdapter.layer,
        InMemorySessionStore.layer[Session],
        InMemorySessionStore.layer[LoginInProgress],
        SessionServiceLive.layer,
        RegistrationServiceLive.layer,
        OrganizationRequestServiceLive.layer,
        OnboardingServiceLive.layer,
        AgentProfileServiceLive.layer,
        StartServiceLive.layer
      )
