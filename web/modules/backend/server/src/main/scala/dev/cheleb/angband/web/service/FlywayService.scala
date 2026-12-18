package dev.cheleb.angband.web.service

import dev.cheleb.angband.web.config.DatabaseConfig
import org.flywaydb.core.Flyway
import zio.*

/**
 * Applies the SQL migrations of src/main/resources/db/migration at startup. A
 * failure stops the server: no automatic repair, which would hide a changed or
 * half-applied migration.
 */
trait FlywayService:
  def runMigrations(): Task[Unit]

object FlywayService:
  def runMigrations: Task[Unit] =
    ZIO
      .serviceWithZIO[FlywayService](_.runMigrations())
      .provide(FlywayServiceLive.configuredLayer)

class FlywayServiceLive private (flyway: Flyway) extends FlywayService:
  override def runMigrations(): Task[Unit] = ZIO.attemptBlocking(flyway.migrate()).unit

object FlywayServiceLive:
  val layer: RLayer[DatabaseConfig, FlywayService] = ZLayer(
    for
      config <- ZIO.service[DatabaseConfig]
      flyway <- ZIO.attempt(
                  Flyway
                    .configure()
                    .loggers("slf4j")
                    .dataSource(config.url, config.user, config.password)
                    .load()
                )
    yield FlywayServiceLive(flyway)
  )

  val configuredLayer: TaskLayer[FlywayService] = DatabaseConfig.layer >>> layer
