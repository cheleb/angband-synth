package dev.cheleb.angband.web.fake

import com.atlassian.oai.validator.OpenApiInteractionValidator
import com.atlassian.oai.validator.model.{Request as Asked, SimpleResponse}
import com.atlassian.oai.validator.report.ValidationReport
import zio.*
import zio.http.*
import zio.json.*
import zio.json.ast.Json

import scala.io.Source
import scala.jdk.CollectionConverters.*

/**
 * The fake answers as angband-api would (plans/web-standalone.md, step D): each
 * JSON answer under /v1 agrees with `api/openapi.yaml` as it is in this
 * checkout, its schema and its status, and a problem's code is one the contract
 * lists for its status. An answer that doesn't becomes a 500 whose detail says
 * why, and is logged: the spec that caused it fails, and so does the page in
 * development.
 *
 * Not checked: streams (Server-Sent Events, a run's output, `exec`'s
 * WebSocket), and the pages that stand for GitHub's.
 */
object ContractCheck:

  val contract: String = Source.fromResource("angband-openapi.yaml").mkString

  private lazy val validator = OpenApiInteractionValidator.createForInlineApiSpecification(contract).build()

  /**
   * The codes each status may carry, as the contract's `Problem` answer lists
   * them: "Codes by status: 400 `invalid`, `login_expired`; 401 …".
   */
  lazy val codesByStatus: Map[Int, Set[String]] =
    val listed = contract.linesIterator
      .dropWhile(!_.contains("Codes by status:"))
      .takeWhile(!_.trim.startsWith("content:"))
      .mkString(" ")
    """(\d{3})((?:\s*`[a-z_]+`,?)+)""".r
      .findAllMatchIn(listed)
      .map(m => m.group(1).toInt -> "`([a-z_]+)`".r.findAllMatchIn(m.group(2)).map(_.group(1)).toSet)
      .toMap

  /**
   * What's wrong with this answer, if anything.
   */
  def problems(method: Method, path: String, status: Int, contentType: Option[String], body: String): List[String] =
    val answer = SimpleResponse.Builder.status(status)
    contentType.foreach(answer.withContentType)
    val report = validator.validateResponse(path, Asked.Method.valueOf(method.name), answer.withBody(body).build())
    val schema = report.getMessages.asScala.toList
      .filter(_.getLevel == ValidationReport.Level.ERROR)
      .map(m => s"${m.getKey}: ${m.getMessage}")
    (schema ++ (if status >= 400 then problemCode(status, body) else Nil)).distinct
      .map(p => s"$method $path $status: $p")

  private def problemCode(status: Int, body: String): List[String] =
    body.fromJson[Json.Obj].toOption.flatMap(_.get("code")).flatMap(_.asString) match
      case None                                                             => Nil // the schema's check says so
      case Some(code) if codesByStatus.get(status).exists(_.contains(code)) => Nil
      case Some(code)                                                       =>
        List(
          s"code $code: the contract lists ${codesByStatus.get(status).fold("none")(_.toList.sorted.mkString(", "))} for $status"
        )

  /**
   * A problem's own status: our client's endpoints declare none, as it reads
   * the problem's, so Tapir answers each with 400. angband-api answers with the
   * problem's status, and so does the fake.
   */
  private def statusOf(response: Response, contentType: Option[String], body: String): Status =
    if !contentType.exists(_.contains("problem+json")) then response.status
    else
      body
        .fromJson[Json.Obj]
        .toOption
        .flatMap(_.get("status"))
        .flatMap(_.asNumber)
        .map(n => Status.fromInt(n.value.intValue))
        .getOrElse(response.status)

  /**
   * These routes, their answers checked.
   */
  def around(routes: Routes[Any, Response]): Routes[Any, Response] =
    routes @@ HandlerAspect.interceptHandlerStateful(
      Handler.fromFunction[Request](request => (request, (request, ())))
    )(Handler.fromFunctionZIO[(Request, Response)]((request, response) => checked(request, response)))

  private def checked(request: Request, response: Response): UIO[Response] =
    val path        = request.url.path.encode
    val contentType = response.header(Header.ContentType).map(_.renderedValue)
    if !path.startsWith("/v1/") || !contentType.exists(_.contains("json")) then ZIO.succeed(response)
    else
      response.body.asString.orDie.flatMap { body =>
        val answered = statusOf(response, contentType, body)
        problems(request.method, path, answered.code, contentType, body) match
          case Nil   => ZIO.succeed(response.copy(status = answered, body = Body.fromString(body)))
          case found =>
            val detail = found.mkString("; ")
            ZIO.logError(s"the fake broke angband-api's contract: $detail") *>
              ZIO.succeed(
                Response(
                  Status.InternalServerError,
                  Headers(Header.ContentType(MediaType.application.`problem+json`)),
                  Body.fromString(
                    Json
                      .Obj(
                        "title"  -> Json.Str("The fake broke angband-api's contract"),
                        "status" -> Json.Num(500),
                        "code"   -> Json.Str("internal"),
                        "detail" -> Json.Str(detail)
                      )
                      .toJson
                  )
                )
              )
      }
