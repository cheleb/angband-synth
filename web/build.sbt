import org.scalajs.linker.interface.ModuleSplitStyle

import com.typesafe.sbt.packager
import Dependencies.*
import DeploymentSettings.*

val scala3 = "3.10.1"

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
  // Here, not at the top of this file: sbt 2 gives a setting on its own to every module.
  .settings(
    name           := "Angband Mairon Console",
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
    buildInfoPackage := "dev.cheleb.angband.web",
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
// angband-api as this backend calls it: Tapir endpoints written by hand, checked
// by its tests against ../api/openapi.yaml, the only file read outside web/.
//
lazy val angbandApi = project
  .in(file("modules/backend/angband-api"))
  .settings(
    angbandApiDependencies,
    testingDependencies,
    Test / resourceGenerators += Def.task {
      val contract = (ThisBuild / baseDirectory).value.getParentFile / "api" / "openapi.yaml"
      val copy     = (Test / resourceManaged).value / "angband-openapi.yaml"
      IO.copyFile(contract, copy)
      Seq(copy)
    }.taskValue,
    publish / skip := true
  )

//
// A stand-in for angband-api and for GitHub's page (plans/web-standalone.md): the server's tests run against it, and
// so do the pages in development (scripts/fake-api.sh), with no cluster and no GitHub.
//
lazy val fakeApi = project
  .in(file("modules/backend/fake-api"))
  .enablePlugins(JavaAppPackaging) // fakeApi/stage: its image's content (make web-fake-image)
  .dependsOn(angbandApi)
  .settings(
    Compile / mainClass := Some("dev.cheleb.angband.web.fake.FakeAngbandApiMain"),
    // Its answers are checked against the API's contract (ContractCheck), as it is in this checkout.
    Compile / resourceGenerators += Def.task {
      val contract = (ThisBuild / baseDirectory).value.getParentFile / "api" / "openapi.yaml"
      val copy     = (Compile / resourceManaged).value / "angband-openapi.yaml"
      IO.copyFile(contract, copy)
      Seq(copy)
    }.taskValue,
    Universal / packager.Keys.stagingDirectory := (ThisBuild / baseDirectory).value / "target" / "stage" / "fake-api",
    fakeApiDependencies,
    testingDependencies,
    serverOverrides,
    publish / skip := true
  )

//
// HTTP server: controllers, services, configuration.
//
val writeLockfile =
  taskKey[File]("The server's libraries and their versions, for the vulnerability scan (make web-vuln)")

lazy val server = project
  .in(file("modules/backend/server"))
  .enablePlugins(FullstackPlugin, JavaAppPackaging, DockerPlugin, AshScriptPlugin)
  .dependsOn(shared.jvm)
  .dependsOn(domainBackend)
  .dependsOn(persistenceMagnum)
  .dependsOn(angbandApi)
  .dependsOn(fakeApi % Test)
  .settings(
    fork := true,
    // What the Makefile and the images read has a fixed place: sbt 2's own folders have the Scala version in their names.
    Universal / packager.Keys.stagingDirectory := (ThisBuild / baseDirectory).value / "target" / "stage" / "server",
    // sbt has no lock file, and its jars don't all say what they are: the scanner reads this one, in Gradle's format.
    writeLockfile := Def.uncached { // written each time: sbt 2 keeps a task's result otherwise
      val file    = (ThisBuild / baseDirectory).value / "target" / "gradle.lockfile"
      val modules = (Runtime / externalDependencyClasspath).value
        .flatMap(_.get(moduleIDStr))
        .map(Classpaths.moduleIdJsonKeyFormat.read)
      val lines = modules.map(m => s"${m.organization}:${m.name}:${m.revision}=runtimeClasspath").distinct.sorted
      IO.writeLines(file, "# Written by server/writeLockfile" +: lines :+ "empty=")
      file
    },
    // The development server's settings: docker-compose.yml's database, Vite's pages, the stand-in for angband-api
    // (scripts/fake-api.sh), and the API's documentation at /docs.
    // Read each time: sbt 2 would keep the values of the first run, whatever FAKE_API_PORT says since.
    reStart / envVars := Def.uncached(
      (reStart / envVars).value ++ Map(
        "DATABASE_USER"     -> "docker",
        "DATABASE_PASSWORD" -> "docker",
        "SERVER_DOCS"       -> "true",
        "SERVER_ORIGIN"     -> "http://localhost:5173",
        "ANGBAND_API_URL"   -> sys.env.getOrElse(
          "ANGBAND_API_URL",
          s"http://localhost:${sys.env.getOrElse("FAKE_API_PORT", "8888")}" // the stand-in's, scripts/fake-api.sh
        )
      )
    ),
    serverDependencies,
    serverOverrides,
    testingDependencies,
    publish / skip := true
  )

lazy val backend = project
  .in(file("modules/backend"))
  .aggregate(
    domainBackend,
    persistenceMagnum,
    angbandApi,
    fakeApi,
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
            .withModuleSplitStyle(ModuleSplitStyle.SmallModulesFor(List("dev.cheleb.angband.web")))
      }
    },
    clientDependencies,
    publish / skip := true
  )
