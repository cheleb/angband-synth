package dev.cheleb.angband.web.run

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * One of the user's runs, as the pages show it. `state` is angband-api's word
 * (`api/openapi.yaml`), kept as text: it may add some.
 */
final case class Run(
  name: String,
  repository: String,
  state: String,
  startedAt: Option[OffsetDateTime] = None,
  durationSeconds: Option[Int] = None,
  exitCode: Option[Int] = None,
  reason: Option[String] = None,
  trigger: Option[RunTrigger] = None
) derives JsonCodec,
      Schema:
  /**
   * Its command is done: it will write nothing more.
   */
  def over: Boolean = state != "pending" && state != "running"

final case class RunTrigger(label: String, issue: Int) derives JsonCodec, Schema

/**
 * The end of a run's output. `problem` says why there is no more of it.
 */
final case class OutputEnd(problem: Option[String] = None) derives JsonCodec
