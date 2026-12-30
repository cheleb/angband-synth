package dev.cheleb.angband.web.agent

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * One of the user's agents, as the pages show it. The states are angband-api's
 * words (`api/openapi.yaml`), kept as text: it may add some. `harness` is the
 * coding agent it runs, absent when nothing recorded it as it started.
 */
final case class Agent(
  name: String,
  repository: String,
  state: String,
  detail: Option[String],
  grant: Grant,
  workspace: Workspace,
  harness: Option[String] = None
) derives JsonCodec,
      Schema:

  /**
   * Its repository's owner, on GitHub.
   */
  def organization: String = repository.takeWhile(_ != '/')

object Agent:

  /**
   * The agents by their repository's organization, in alphabetical order; each
   * one's stay in theirs. GitHub's logins ignore case.
   */
  def byOrganization(agents: List[Agent]): List[(String, List[Agent])] =
    agents.groupBy(_.organization.toLowerCase).toList.sortBy(_._1).map((_, its) => (its.head.organization, its))

/**
 * What it may use, until when. An expired one is still `accepted`.
 */
final case class Grant(state: String, reason: Option[String], expiresAt: Option[OffsetDateTime])
    derives JsonCodec,
      Schema

final case class Workspace(state: String) derives JsonCodec, Schema

/**
 * One request the agent made, and the gateway's verdict. `secrets` are names,
 * never values.
 */
final case class Decision(
  time: OffsetDateTime,
  verdict: String,
  method: String,
  host: String,
  path: String,
  secrets: Option[List[String]] = None,
  reason: Option[String] = None,
  detail: Option[String] = None,
  leak: Option[Boolean] = None
) derives JsonCodec,
      Schema:
  def denied: Boolean = verdict == "deny"
  def leaked: Boolean = leak.contains(true)
