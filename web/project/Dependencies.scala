import org.portablescala.sbtplatformdeps.PlatformDepsPlugin.autoImport.*

import sbt.*
import sbt.Keys.*

object Dependencies {

  object Versions {
    val zio                       = "2.1.27"
    val zioJson                   = "1.1.3"
    val zioConfig                 = "4.1.3"
    val zioLogging                = "2.5.5"
    val tapir                     = "1.14.2"
    val sttp                      = "4.1.3"
    val sttpApispec               = "0.12.1"
    val circeYaml                 = "1.15.0"
    val munit                     = "1.3.6"
    val scalajsDom                = "2.8.1"
    val zioLaminarTapir           = "8.2.1"
    val zioMagnum                 = "4.2.2"
    val chimney                   = "2.1.2"
    val flyway                    = "13.13.0"
    val postgresql                = "42.7.15"
    val zioOpenTelemetryBootstrap = "0.0.5"
    val otelRuntimeTelemetry      = "2.33.1-alpha"
    val laminar                   = "17.2.1"
    val frontroute                = "0.19.0"
    val webawesomeLaminar         = "3.14.1"
    val bouncyCastle              = "1.87"
    val openApiValidator          = "3.0.0"
  }

  val testingDependencies =
    libraryDependencies ++= Seq(
      "dev.zio"       %%% "zio-test"     % Versions.zio   % Test,
      "dev.zio"       %%% "zio-test-sbt" % Versions.zio   % Test,
      "org.scalameta" %%% "munit"        % Versions.munit % Test
    )

  val sharedDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir" %%% "tapir-core"       % Versions.tapir,
      "com.softwaremill.sttp.tapir" %%% "tapir-json-zio"   % Versions.tapir,
      "dev.cheleb"                  %%% "zio-tapir-shared" % Versions.zioLaminarTapir,
      "dev.zio"                     %%% "zio-json"         % Versions.zioJson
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
      "dev.zio"       %% "zio-json"                 % Versions.zioJson,
      "org.postgresql" % "postgresql"               % Versions.postgresql
    )

  val angbandApiDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir"   %% "tapir-core"         % Versions.tapir,
      "com.softwaremill.sttp.tapir"   %% "tapir-json-zio"     % Versions.tapir,
      "com.softwaremill.sttp.tapir"   %% "tapir-sttp-client4" % Versions.tapir,
      "com.softwaremill.sttp.tapir"   %% "tapir-zio"          % Versions.tapir,
      "com.softwaremill.sttp.client4" %% "zio"                % Versions.sttp,
      "dev.zio"                       %% "zio-json"           % Versions.zioJson,
      "com.softwaremill.sttp.tapir"   %% "tapir-openapi-docs" % Versions.tapir       % Test,
      "com.softwaremill.sttp.apispec" %% "openapi-circe"      % Versions.sttpApispec % Test,
      "io.circe"                      %% "circe-yaml"         % Versions.circeYaml   % Test
    )

  // The stand-in for angband-api and GitHub's page (modules/backend/fake-api): a zio-http server of Tapir endpoints.
  val fakeApiDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir" %% "tapir-zio-http-server"         % Versions.tapir,
      "com.atlassian.oai"            % "swagger-request-validator-core" % Versions.openApiValidator
    )

  val serverDependencies =
    libraryDependencies ++= Seq(
      "com.softwaremill.sttp.tapir"     %% "tapir-zio"                       % Versions.tapir,
      "com.softwaremill.sttp.tapir"     %% "tapir-zio-http-server"           % Versions.tapir,
      "com.softwaremill.sttp.tapir"     %% "tapir-json-zio"                  % Versions.tapir,
      "com.softwaremill.sttp.tapir"     %% "tapir-swagger-ui-bundle"         % Versions.tapir,
      "dev.cheleb"                      %% "zio-tapir-server"                % Versions.zioLaminarTapir,
      "dev.zio"                         %% "zio-config"                      % Versions.zioConfig,
      "dev.zio"                         %% "zio-config-magnolia"             % Versions.zioConfig,
      "dev.zio"                         %% "zio-config-typesafe"             % Versions.zioConfig,
      "dev.zio"                         %% "zio-logging"                     % Versions.zioLogging,
      "dev.zio"                         %% "zio-logging-slf4j2-bridge"       % Versions.zioLogging,
      "org.flywaydb"                     % "flyway-core"                     % Versions.flyway,
      "org.flywaydb"                     % "flyway-database-postgresql"      % Versions.flyway,
      "dev.cheleb"                      %% "zio-opentelemetry-bootstrap"     % Versions.zioOpenTelemetryBootstrap,
      "com.softwaremill.sttp.tapir"     %% "tapir-zio-opentelemetry"         % Versions.tapir,
      "com.softwaremill.sttp.tapir"     %% "tapir-opentelemetry-metrics"     % Versions.tapir,
      "io.opentelemetry.instrumentation" % "opentelemetry-runtime-telemetry" % Versions.otelRuntimeTelemetry
    )

  // Not ours, brought in by the server's libraries: 1.84 has known vulnerabilities (GHSA-9pwp-9qqc-pr26,
  // GHSA-qp49-qgx5-5m26). Remove it once they bring 1.85 or later.
  val serverOverrides =
    dependencyOverrides ++= Seq("bcprov-jdk18on", "bcpkix-jdk18on", "bcutil-jdk18on")
      .map("org.bouncycastle" % _ % Versions.bouncyCastle)

  val clientDependencies =
    libraryDependencies ++= Seq(
      "com.raquo"           %%% "laminar"            % Versions.laminar,
      "io.frontroute"       %%% "frontroute"         % Versions.frontroute,
      "dev.cheleb"          %%% "zio-tapir-laminar"  % Versions.zioLaminarTapir,
      "io.github.nguyenyou" %%% "webawesome-laminar" % Versions.webawesomeLaminar,
      "org.scala-js"        %%% "scalajs-dom"        % Versions.scalajsDom
    )
}
