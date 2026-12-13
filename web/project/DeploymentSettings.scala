import com.typesafe.sbt.packager.docker.DockerPlugin.autoImport.*
import com.typesafe.sbt.packager.Keys.packageName

import sbt.*
import sbt.Keys.*

object DeploymentSettings {

  //
  // Build mode, from the MOD environment variable:
  // - dev (default): ESModule, small modules, fast reload with Vite
  // - ESModule:      production bundle
  //
  val mode: String = sys.env.getOrElse("MOD", "dev")

  lazy val dockerSettings: Seq[Setting[?]] = Seq(
    Docker / packageName := "mairon-console",
    Docker / dockerUsername := sys.env.get("DOCKER_USERNAME"),
    Docker / dockerRepository := sys.env.get("DOCKER_REGISTRY"),
    dockerBaseImage := "azul/zulu-openjdk-alpine:25-jre-latest",
    dockerUpdateLatest := true,
    dockerExposedPorts := Seq(8080)
  )
}
