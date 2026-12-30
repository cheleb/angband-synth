package dev.cheleb.angband.web.run

import dev.cheleb.angband.web.Pages
import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * Whose runs: the user's, or those a label starts for the organization, which
 * only admins may read. `path` is where they are, for the pages and for the
 * server's API alike.
 */
enum RunOwner(val path: String):
  case Me           extends RunOwner(Pages.runs)
  case Organization extends RunOwner(Pages.organizationRuns)

/**
 * A run, as the pages show it. `state` is angband-api's word
 * (`api/openapi.yaml`), kept as text: it may add some. `harness` is the coding
 * agent its image runs, absent when nothing recorded it as it started.
 */
final case class Run(
  name: String,
  repository: String,
  state: String,
  startedAt: Option[OffsetDateTime] = None,
  durationSeconds: Option[Int] = None,
  exitCode: Option[Int] = None,
  reason: Option[String] = None,
  trigger: Option[RunTrigger] = None,
  harness: Option[String] = None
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
