package com.example.maironconsole.config

import zio.*
import zio.config.magnolia.deriveConfig

final case class DatabaseConfig(url: String, user: String, password: String, maximumPoolSize: Int)

object DatabaseConfig:
  given Config[DatabaseConfig] = deriveConfig[DatabaseConfig]

  val layer: ZLayer[Any, Config.Error, DatabaseConfig] = Configs.makeConfigLayer[DatabaseConfig]("db")
