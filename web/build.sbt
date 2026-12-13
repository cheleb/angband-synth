import org.scalajs.linker.interface.ModuleSplitStyle

import Dependencies.*
import DeploymentSettings.*

val scala3 = "3.10.1"

name := "Angband Mairon Console"

inThisBuild(
  List(
    organization                            := "dev.cheleb",
    scalaVersion                            := scala3,
    dependencyOverrides += "org.scala-lang" %% "scala3-library" % scala3, // Scala.js workaround
    semanticdbEnabled                       := true,
    semanticdbVersion                       := scalafixSemanticdb.revision,
    fullstackJsProject                      := client,
    fullstackJvmProject                     := Some(server),
    scalacOptions ++= Seq(
      "-deprecation",
      "-feature",
      "-unchecked",
      "-Wunused:all"
    ),
    run / fork := true,
    testFrameworks += new TestFramework("zio.test.sbt.ZTestFramework")
  )
)

lazy val root = project
  .in(file("."))
  .aggregate(
    backend,
    domain.js,
    domain.jvm,
    shared.js,
    shared.jvm,
    client
  )
  .disablePlugins(RevolverPlugin)
  .settings(
    publish / skip := true
  )

//
// Pure domain model, shared by the backend and the client (JVM + JS).
//
lazy val domain = crossProject(JSPlatform, JVMPlatform)
  .crossType(CrossType.Pure)
  .in(file("modules/domain"))
  .settings(
    publish / skip := true
  )

//
// Code shared between server and client: endpoints, views, errors.
//
lazy val shared = crossProject(JSPlatform, JVMPlatform)
  .crossType(CrossType.Pure)
  .in(file("modules/shared"))
  .dependsOn(domain)
  .enablePlugins(BuildInfoPlugin)
  .settings(
    buildInfoKeys    := Seq[BuildInfoKey](name, version, scalaVersion, sbtVersion),
    buildInfoPackage := "com.example.maironconsole",
    sharedDependencies,
    testingDependencies,
    publish / skip := true
  )

//
// Backend domain: ports (traits) implemented by the persistence adapters.
//
lazy val domainBackend = project
  .in(file("modules/backend/domain"))
  .dependsOn(domain.jvm)
  .settings(
    domainBackendDependencies,
    publish / skip := true
  )

//
// Persistence adapters implemented with ZIO-Magnum.
//
lazy val persistenceMagnum = project
  .in(file("modules/backend/persistence/magnum"))
  .dependsOn(domainBackend)
  .settings(
    persistenceMagnumDependencies,
    publish / skip := true
  )

//
// HTTP server: controllers, services, configuration.
//
lazy val server = project
  .in(file("modules/backend/server"))
  .enablePlugins(FullstackPlugin, JavaAppPackaging, DockerPlugin, AshScriptPlugin)
  .settings(dockerSettings)
  .dependsOn(shared.jvm)
  .dependsOn(domainBackend)
  .dependsOn(persistenceMagnum)
  .settings(
    fork := true,
    serverDependencies,
    testingDependencies,
    publish / skip := true
  )

lazy val backend = project
  .in(file("modules/backend"))
  .aggregate(
    domainBackend,
    persistenceMagnum,
    server
  )
  .disablePlugins(RevolverPlugin)
  .settings(
    publish / skip := true
  )

//
// Scala.js client, bundled by Vite (see modules/client/vite.config.js).
//
lazy val client = project
  .in(file("modules/client"))
  .enablePlugins(ScalaJSPlugin)
  .disablePlugins(RevolverPlugin)
  .dependsOn(shared.js)
  .settings(
    scalaJSUseMainModuleInitializer := true,
    scalaJSLinkerConfig ~= { config =>
      mode match {
        case "ESModule" =>
          config.withModuleKind(ModuleKind.ESModule)
        case _ =>
          config
            .withModuleKind(ModuleKind.ESModule)
            .withSourceMap(false)
            .withModuleSplitStyle(ModuleSplitStyle.SmallModulesFor(List("com.example.maironconsole")))
      }
    },
    clientDependencies,
    publish / skip := true
  )

Test / fork := false
