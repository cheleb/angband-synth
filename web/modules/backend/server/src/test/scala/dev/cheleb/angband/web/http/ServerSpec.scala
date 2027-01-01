package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.Pages
import sttp.tapir.server.ziohttp.ZioHttpInterpreter
import zio.*
import zio.http.{Request, URL}
import zio.test.*

object ServerSpec extends ZIOSpecDefault:

  private def get(path: String): Task[(Int, String)] =
    for
      url      <- ZIO.fromEither(URL.decode(path))
      response <- ZIO.scoped(
                    ZioHttpInterpreter()
                      .toHttp(Server.staticEndpoints)
                      .runZIO(Request.get(url))
                      .flatMap(r => r.body.asString.map(r.status.code -> _))
                  )
    yield response

  def spec = suite("the pages' files")(
    test("every page is the index") {
      ZIO
        .foreach(
          "/" :: "/index.html" :: s"/${Pages.agents}/orca" :: s"/${Pages.runs}/orca-x7k2p" :: s"/${Pages.organizations}/org-c" :: s"/${Pages.onboardings}/org-c" :: Pages.all
            .map("/" + _)
        )(get)
        .map { answers =>
          assertTrue(answers.forall((status, body) => status == 200 && body.contains("the index")))
        }
    },
    test("anything else isn't") {
      ZIO
        .foreach(
          List("/nope", "/nope.js", "/api/nope", "/login", "/login/nope", "/agents/orca/nope", "/runs/orca-x7k2p/nope")
        )(
          get
        )
        .map(a => assertTrue(a.forall(_._1 == 404)))
    }
  )
