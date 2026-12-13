package dev.cheleb.angband.web.angbandapi

import sttp.model.MediaType
import sttp.tapir.*
import sttp.tapir.json.zio.*
import zio.json.JsonCodec

/**
 * angband-api's operations, as this backend calls them. Written by hand from
 * `api/openapi.yaml`, the source of truth, whose paths are under `/v1`.
 * `AngbandApiContractSpec` fails when the two disagree: it checks everything in
 * `all`, so add each new endpoint there.
 */
object AngbandApi:

  private val base: PublicEndpoint[Unit, Problem, Unit, Any] = endpoint.errorOut(Problem.body)

  val info: PublicEndpoint[Unit, Problem, Info, Any] =
    base.get.in("info").out(jsonBody[Info])

  val all: List[AnyEndpoint] = List(info)

/**
 * Tapir documents every list as optional, though reading one fails when it's
 * missing. Here a list is required unless it's an `Option`, so that
 * `AngbandApiContractSpec` sees what we need.
 */
given [T: Schema]: Schema[List[T]] = Schema.schemaForIterable[T, List].copy(isOptional = false)

/**
 * `login` stays text: a login method added to the API must not make its answer
 * unreadable.
 */
final case class Info(version: String, minClientVersions: Map[String, String], login: List[String])
    derives JsonCodec,
      Schema

/**
 * RFC 9457. `code` is what to act on; it stays text, as codes are added.
 */
final case class Problem(title: String, status: Int, code: String, detail: Option[String]) derives JsonCodec, Schema

object Problem:

  private final case class ProblemJson() extends CodecFormat:
    override val mediaType: MediaType = MediaType("application", "problem+json")

  val body: EndpointIO.Body[String, Problem] = stringBodyUtf8AnyFormat(zioCodec[Problem].format(ProblemJson()))
