package dev.cheleb.angband.web.agent

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * What to start an agent with. `credentials`: provider → choice.
 */
final case class NewAgent(
  repository: String,
  profile: Option[String],
  ttlSeconds: Int,
  credentials: Map[String, String]
) derives JsonCodec,
      Schema

object NewAgent:
  /**
   * The name an agent has unless it's given one: its repository's, as with the
   * command line.
   */
  def nameFor(repository: String): String = repository.trim.split('/').lastOption.getOrElse("").toLowerCase

/**
 * A start that goes on, or ended a moment ago: its steps so far, for people.
 */
final case class Start(wanted: NewAgent, steps: List[String] = Nil, end: Option[StartEnd] = None) derives JsonCodec

/**
 * `problem`: why it stopped. None, the agent is up.
 */
final case class StartEnd(problem: Option[String] = None) derives JsonCodec

/**
 * What can be chosen for a new agent.
 */
final case class StartChoices(defaultProfile: String, profiles: List[Profile], providers: List[Provider])
    derives JsonCodec,
      Schema:

  /**
   * Those the profile's harness uses: angband-api refuses a credential for
   * another. All of them when it is too old to say.
   */
  def providersOf(profile: String): List[Provider] =
    val used = profiles.find(_.name == profile).flatMap(_.credentials)
    providers.filter(p => used.forall(_.contains(p.name)))

/**
 * What an agent with this profile may use (secrets, by name) and reach.
 * `credentials`: the providers its harness uses.
 */
final case class Profile(
  name: String,
  secrets: List[String],
  hosts: List[String],
  harness: Option[String] = None,
  credentials: Option[List[String]] = None
) derives JsonCodec,
      Schema

/**
 * Who answers the agent's model calls, for instance. `chosen`: the user's own
 * default, or else the cluster's.
 */
final case class Provider(name: String, chosen: String, choices: List[Choice]) derives JsonCodec, Schema

/**
 * `personal`: the user's own secret, not the organization's.
 */
final case class Choice(name: String, secret: String, hosts: List[String], personal: Boolean) derives JsonCodec, Schema

final case class Extension(ttlSeconds: Int) derives JsonCodec, Schema

final case class Expiry(expiresAt: OffsetDateTime) derives JsonCodec, Schema
