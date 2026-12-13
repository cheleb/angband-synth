package dev.cheleb.angband.web.config

import zio.*
import zio.config.magnolia.deriveConfig

final case class ServerConfig(port: Int, docs: Boolean)

object ServerConfig:
  given Config[ServerConfig] = deriveConfig[ServerConfig]

  val layer: ZLayer[Any, Config.Error, ServerConfig] = Configs.makeConfigLayer[ServerConfig]("server")
