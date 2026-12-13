package dev.cheleb.angband.web.config

import zio.*
import zio.config.magnolia.deriveConfig

/**
 * `origin`: what the browser has in its address bar, `https://<host>`. Only
 * pages from there may change anything.
 */
final case class ServerConfig(port: Int, docs: Boolean, origin: String)

object ServerConfig:
  given Config[ServerConfig] =
    deriveConfig[ServerConfig].validate("server.origin: want http(s)://<host>, without a path")(config =>
      config.origin.matches("https?://[^/?#]+")
    )

  val layer: ZLayer[Any, Config.Error, ServerConfig] = Configs.makeConfigLayer[ServerConfig]("server")
