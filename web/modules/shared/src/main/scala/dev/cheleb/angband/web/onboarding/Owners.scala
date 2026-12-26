package dev.cheleb.angband.web.onboarding

import sttp.tapir.Schema
import zio.json.JsonCodec

/**
 * The GitHub organizations Angband can work in. `others`: one that isn't listed
 * may do too, where Angband's configuration doesn't name its own.
 */
final case class Owners(owners: List[String], others: Boolean) derives JsonCodec, Schema
