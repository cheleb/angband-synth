package dev.cheleb.angband.web.onboarding

import sttp.tapir.Codec.PlainCodec
import sttp.tapir.{Codec, Schema}
import zio.json.JsonCodec

/**
 * The GitHub organizations the user may choose from: those an admin granted
 * them, where Angband is ready. `others`: one that isn't listed may do too,
 * where Angband's configuration doesn't name its own.
 */
final case class Owners(owners: List[String], others: Boolean) derives JsonCodec, Schema

/**
 * What a repository is chosen for: an agent (with its profile), or to have its
 * labels start runs.
 */
enum RepositoryUse:
  case Agent, Declaration

object RepositoryUse:
  given PlainCodec[RepositoryUse] =
    Codec.derivedEnumeration[String, RepositoryUse](
      word => RepositoryUse.values.find(_.toString.toLowerCase == word),
      _.toString.toLowerCase
    )
