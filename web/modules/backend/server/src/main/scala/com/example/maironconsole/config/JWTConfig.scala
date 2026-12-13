package com.example.maironconsole.config

import zio.*
import zio.config.magnolia.deriveConfig

final case class JWTConfig(secret: String, issuer: String, ttl: Duration)

object JWTConfig:
  given Config[JWTConfig] = deriveConfig[JWTConfig]

  val layer: ZLayer[Any, Config.Error, JWTConfig] = Configs.makeConfigLayer[JWTConfig]("jwt")
