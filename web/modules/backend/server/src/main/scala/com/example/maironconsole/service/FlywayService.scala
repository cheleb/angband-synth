package com.example.maironconsole.service

import com.example.maironconsole.config.DatabaseConfig
import org.flywaydb.core.Flyway
import zio.*

/**
 * Applies the SQL migrations of src/main/resources/db/migration at startup.
 */
trait FlywayService:
  def runMigrations(): Task[Unit]
  def runRepair(): Task[Unit]

object FlywayService:
  def runMigrations: Task[Unit] =
    ZIO
      .serviceWithZIO[FlywayService] { flyway =>
        flyway.runMigrations().catchAll { e =>
          ZIO.logError(s"Error running migrations: ${e.getMessage()}") *>
            flyway.runRepair() *> flyway.runMigrations()
        }
      }
      .provide(FlywayServiceLive.configuredLayer)

class FlywayServiceLive private (flyway: Flyway) extends FlywayService:
  override def runMigrations(): Task[Unit] = ZIO.attemptBlocking(flyway.migrate()).unit
  override def runRepair(): Task[Unit]     = ZIO.attemptBlocking(flyway.repair()).unit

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
