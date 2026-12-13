package dev.cheleb.angband.web.config

import dev.cheleb.angband.web.BuildInfo
import dev.cheleb.angband.web.angbandapi.AngbandClientConfig
import sttp.model.Uri
import zio.*
import zio.config.magnolia.deriveConfig

/**
 * Where angband-api is, without its `/v1`.
 */
final case class AngbandConfig(apiUrl: String)

object AngbandConfig:
  given Config[AngbandConfig] = deriveConfig[AngbandConfig]

  val clientLayer: TaskLayer[AngbandClientConfig] =
    Configs.makeConfigLayer[AngbandConfig]("angband") >>> ZLayer.fromFunction((config: AngbandConfig) =>
      AngbandClientConfig(Uri.unsafeParse(config.apiUrl), BuildInfo.version)
    )
