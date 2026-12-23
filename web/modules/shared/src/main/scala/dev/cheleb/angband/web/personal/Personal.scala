package dev.cheleb.angband.web.personal

import dev.cheleb.angband.web.agent.Provider
import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * What is the user's own: the credential each provider uses unless they choose
 * another when starting an agent, and their personal secrets.
 */
final case class Personal(providers: List[Provider], secrets: List[PersonalSecret]) derives JsonCodec, Schema

/**
 * A personal secret, by name: no answer has its value. `storedAt`: when the
 * user stored theirs, if they did. `usedBy`: the credentials that need it, as
 * `provider: choice`.
 */
final case class PersonalSecret(name: String, storedAt: Option[OffsetDateTime], usedBy: List[String])
    derives JsonCodec,
      Schema

/**
 * Provider → the user's default choice.
 */
final case class Defaults(credentials: Map[String, String]) derives JsonCodec, Schema

/**
 * A secret's value, from the page to angband-api: nothing prints it.
 */
final case class SecretValue(value: String) derives JsonCodec, Schema:
  override def toString: String = "SecretValue(<hidden>)"

object SecretValue:
  /**
   * angband-api's own limit.
   */
  val maxLength = 16384
