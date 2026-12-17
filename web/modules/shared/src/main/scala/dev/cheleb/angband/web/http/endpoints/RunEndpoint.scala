package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.run.{Run, RunOwner}
import sttp.tapir.*
import sttp.tapir.json.zio.*

object RunEndpoint extends BaseEndpoint:

  val name: EndpointInput.PathCapture[String] = Names.in("run")

  def list(owner: RunOwner): PublicEndpoint[Unit, Throwable, List[Run], Any] = baseEndpoint
    .tag("runs")
    .name(owner.path)
    .get
    .in(owner.path)
    .out(jsonBody[List[Run]])
    .description(s"The runs, oldest first (${owner.toString.toLowerCase}'s)")

  def one(owner: RunOwner): PublicEndpoint[String, Throwable, Run, Any] = baseEndpoint
    .tag("runs")
    .name(s"${owner.path}: one")
    .get
    .in(owner.path / name)
    .out(jsonBody[Run])
    .description("One run")

  /**
   * The user's own only: nobody stops the organization's.
   */
  val stop: PublicEndpoint[String, Throwable, Unit, Any] = baseEndpoint
    .tag("runs")
    .name("stop a run")
    .delete
    .in(RunOwner.Me.path / name)
    .description("Stop a run, or remove one that is over")

  /**
   * What it writes, live, for the browser's own `EventSource`: `output` events,
   * each with a JSON string, then `end` with an `OutputEnd`. Opened again, it
   * starts from the beginning. Declared on the server only, as a page can't
   * type a stream.
   */
  def outputPath(owner: RunOwner, run: String): String = s"/api/${owner.path}/$run/$output"
  val output                                           = "output"
  val outputEvent                                      = "output"
  val endEvent                                         = "end"
