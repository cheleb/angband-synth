package dev.cheleb.angband.web.account

import sttp.tapir.Schema
import zio.json.JsonCodec

/**
 * Who is signed in, as the pages show them.
 */
final case class Account(github: String, githubId: Long) derives JsonCodec, Schema
