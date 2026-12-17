package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.run.Run
import sttp.tapir.*
import sttp.tapir.json.zio.*

object RunEndpoint extends BaseEndpoint:

  val name: EndpointInput.PathCapture[String] = Names.in("run")

  val list: PublicEndpoint[Unit, Throwable, List[Run], Any] = baseEndpoint
    .tag("runs")
    .name("runs")
    .get
    .in("runs")
    .out(jsonBody[List[Run]])
    .description("The user's runs, oldest first")

  val one: PublicEndpoint[String, Throwable, Run, Any] = baseEndpoint
    .tag("runs")
    .name("run")
    .get
    .in("runs" / name)
    .out(jsonBody[Run])
    .description("One run")

  /**
   * What it writes, live, for the browser's own `EventSource`: `output` events,
   * each with a JSON string, then `end` with an `OutputEnd`. Opened again, it
   * starts from the beginning. Declared on the server only, as a page can't
   * type a stream.
   */
  def outputPath(run: String): String = s"/api/runs/$run/$output"
  val output                          = "output"
  val outputEvent                     = "output"
  val endEvent                        = "end"
