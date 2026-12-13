package dev.cheleb.angband.web.angbandapi

import io.circe.Json
import io.circe.syntax.*
import io.circe.yaml.parser
import sttp.apispec.openapi.circe.*
import sttp.tapir.AnyEndpoint
import sttp.tapir.docs.openapi.{OpenAPIDocsInterpreter, OpenAPIDocsOptions}
import zio.*
import zio.test.*

import scala.io.Source

/**
 * Our endpoints agree with `api/openapi.yaml`, as it is in this checkout (the
 * build copies it into the test's resources).
 */
object AngbandApiContractSpec extends ZIOSpecDefault:

  private val contract: Task[Json] =
    ZIO
      .attempt(Source.fromResource("angband-openapi.yaml").mkString)
      .flatMap(yaml => ZIO.fromEither(parser.parse(yaml)))

  /**
   * Without the 400 that Tapir adds for a body it can't read: that's what a
   * Tapir server answers, and here we are the client.
   */
  private val options = OpenAPIDocsOptions.default.copy(defaultDecodeFailureOutput = _ => None)

  def document(endpoints: List[AnyEndpoint]): Json =
    OpenAPIDocsInterpreter(options).toOpenAPI(endpoints, "ours", "0").asJson.deepDropNullValues

  def spec = suite("angband-api's contract")(
    test("our endpoints agree with it") {
      contract.map(theirs => assertTrue(Contract.problems(document(AngbandApi.all), theirs) == Nil))
    },
    test("and would not, had it changed") {
      for
        theirs <- contract
        info    = theirs.hcursor.downField("components").downField("schemas").downField("Info")
        changed =
          info.downField("properties").downField("version").withFocus(_ => Json.obj("type" -> "integer".asJson)).top
        optional = info.downField("required").withFocus(_ => List("version").asJson).top
        renamed  = theirs.hcursor.downField("paths").withFocus(_.mapObject(_.remove("/info"))).top
      yield assertTrue(
        Contract.problems(document(AngbandApi.all), changed.get) ==
          List("GET /info: answer 200.version: we have string, the API integer"),
        Contract.problems(document(AngbandApi.all), optional.get) == List(
          "GET /info: answer 200.login: we need it, the API may leave it out",
          "GET /info: answer 200.minClientVersions: we need it, the API may leave it out"
        ),
        Contract.problems(document(AngbandApi.all), renamed.get) == List("GET /info: the API has no such path")
      )
    }
  )
