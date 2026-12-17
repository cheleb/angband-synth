package dev.cheleb.angband.web.agent

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * One of the user's agents, as the pages show it. The states are angband-api's
 * words (`api/openapi.yaml`), kept as text: it may add some.
 */
final case class Agent(
  name: String,
  repository: String,
  state: String,
  detail: Option[String],
  grant: Grant,
  workspace: Workspace
) derives JsonCodec,
      Schema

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
