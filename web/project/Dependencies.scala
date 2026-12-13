import org.portablescala.sbtplatformdeps.PlatformDepsPlugin.autoImport.*

import sbt.*
import sbt.Keys.*

object Dependencies {

  object Versions {
    val zio        = "2.1.27"
    val zioJson    = "1.1.3"
    val zioConfig  = "4.1.3"
    val zioLogging = "2.5.5"
    val tapir      = "1.14.2"
    val munit      = "1.3.6"
    val scalajsDom = "2.8.1"
    val zioLaminarTapir = "8.2.1"
    val zioMagnum  = "4.2.1"
    val chimney    = "2.1.2"
    val flyway     = "13.13.0"
    val postgresql = "42.7.15"
    val javaJwt = "4.6.2"
    val zioOpenTelemetryBootstrap = "0.0.5"
    val otelRuntimeTelemetry      = "2.33.1-alpha"
    val laminar    = "17.2.1"
    val frontroute = "0.19.0"
    val laminarFormDerivation = "1.8.5"
    val webawesomeLaminar = "3.14.1"
    val threesjs = "0.3.0"
  }

  val testingDependencies =
    libraryDependencies ++= Seq(
      "dev.zio"       %%% "zio-test"     % Versions.zio   % Test,
      "dev.zio"       %%% "zio-test-sbt" % Versions.zio   % Test,
      "org.scalameta" %%% "munit"        % Versions.munit % Test
    )

  val sharedDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir" %%% "tapir-core"     % Versions.tapir,
      "com.softwaremill.sttp.tapir" %%% "tapir-json-zio" % Versions.tapir,
      "dev.cheleb"                  %%% "zio-tapir-shared" % Versions.zioLaminarTapir,
      "dev.zio"                     %%% "zio-json"       % Versions.zioJson
    )

  val domainBackendDependencies =
    libraryDependencies ++= Seq(
      "dev.zio" %% "zio"         % Versions.zio,
      "dev.zio" %% "zio-streams" % Versions.zio
    )

  val persistenceMagnumDependencies =
    libraryDependencies ++= Seq(
      "io.scalaland"  %% "chimney"                  % Versions.chimney,
      "dev.cheleb"    %% "zio-magnum-opentelemetry" % Versions.zioMagnum,
      "org.postgresql" % "postgresql"               % Versions.postgresql
    )

  val serverDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir" %% "tapir-zio"               % Versions.tapir,
      "com.softwaremill.sttp.tapir" %% "tapir-zio-http-server"   % Versions.tapir,
      "com.softwaremill.sttp.tapir" %% "tapir-json-zio"          % Versions.tapir,
      "com.softwaremill.sttp.tapir" %% "tapir-swagger-ui-bundle" % Versions.tapir,
      "dev.cheleb"                  %% "zio-tapir-server"        % Versions.zioLaminarTapir,
      "dev.zio"                     %% "zio-config"                % Versions.zioConfig,
      "dev.zio"                     %% "zio-config-magnolia"       % Versions.zioConfig,
      "dev.zio"                     %% "zio-config-typesafe"       % Versions.zioConfig,
      "dev.zio"                     %% "zio-logging"               % Versions.zioLogging,
      "dev.zio"                     %% "zio-logging-slf4j2-bridge" % Versions.zioLogging,
      "org.flywaydb"                 % "flyway-core"                % Versions.flyway,
      "org.flywaydb"                 % "flyway-database-postgresql" % Versions.flyway,
      "com.auth0"                    % "java-jwt"                   % Versions.javaJwt,
      "dev.cheleb"                      %% "zio-opentelemetry-bootstrap"     % Versions.zioOpenTelemetryBootstrap,
      "com.softwaremill.sttp.tapir"     %% "tapir-zio-opentelemetry"         % Versions.tapir,
      "com.softwaremill.sttp.tapir"     %% "tapir-opentelemetry-metrics"     % Versions.tapir,
      "io.opentelemetry.instrumentation" % "opentelemetry-runtime-telemetry" % Versions.otelRuntimeTelemetry,
    )

  val clientDependencies =
    libraryDependencies ++= Seq(
      "com.raquo"     %%% "laminar"    % Versions.laminar,
      "io.frontroute" %%% "frontroute" % Versions.frontroute,
      "dev.cheleb" %%% "zio-tapir-laminar" % Versions.zioLaminarTapir,
      "io.github.nguyenyou" %%% "webawesome-laminar"                 % Versions.webawesomeLaminar,
      "dev.cheleb"          %%% "laminar-form-derivation-webawesome" % Versions.laminarFormDerivation,
      "dev.cheleb" %%% "zio-tapir-laminar-webawesome" % Versions.zioLaminarTapir,
      "dev.cheleb" %%% "threesjs" % Versions.threesjs,
      "org.scala-js" %%% "scalajs-dom" % Versions.scalajsDom
    )
}
