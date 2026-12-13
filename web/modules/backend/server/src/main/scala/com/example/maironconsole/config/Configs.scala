package com.example.maironconsole.config

import com.typesafe.config.ConfigFactory
import zio.*
import zio.config.typesafe.TypesafeConfigProvider

object Configs:
  /**
   * Loads a config case class from a path of application.conf.
   */
  def makeConfigLayer[C](path: String)(using conf: Config[C], tag: Tag[C]): ZLayer[Any, Config.Error, C] =
    ZLayer(
      TypesafeConfigProvider
        .fromTypesafeConfig(ConfigFactory.load().getConfig(path))
        .load[C](conf)
    )
