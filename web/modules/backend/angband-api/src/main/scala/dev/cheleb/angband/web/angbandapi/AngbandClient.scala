package dev.cheleb.angband.web.angbandapi

import sttp.client4.*
import sttp.client4.httpclient.zio.HttpClientZioBackend
import sttp.model.Uri
import sttp.tapir.{DecodeResult, Endpoint, PublicEndpoint}
import sttp.tapir.client.sttp4.SttpClientInterpreter
import zio.*

/**
 * angband-api didn't do what we asked.
 */
enum ApiFailure(message: String, cause: Throwable | Null = null) extends Exception(message, cause):
  /**
   * It answered, with a problem.
   */
  case Refused(problem: Problem) extends ApiFailure(s"${problem.code}: ${problem.detail.getOrElse(problem.title)}")

  /**
   * It didn't answer, or nothing we can read.
   */
  case NoAnswer(reason: Throwable) extends ApiFailure(s"angband-api: ${reason.getMessage}", reason)

/**
 * angband-api, called with a user's own token: this backend has no rights of
 * its own there.
 */
trait AngbandClient:
  def startWebLogin(request: WebLoginRequest): IO[ApiFailure, WebLogin]
  def finishWebLogin(request: WebTokenRequest): IO[ApiFailure, Token]
  def me(token: String): IO[ApiFailure, Me]
  def users(token: String): IO[ApiFailure, List[User]]
  def addUser(token: String, addition: UserAddition): IO[ApiFailure, User]

final case class AngbandClientConfig(baseUrl: Uri, version: String)

final class AngbandClientLive private (config: AngbandClientConfig, backend: Backend[Task]) extends AngbandClient:

  private val interpreter = SttpClientInterpreter()
  private val base        = Some(config.baseUrl.addPath("v1"))

  override def startWebLogin(request: WebLoginRequest): IO[ApiFailure, WebLogin] =
    open(AngbandApi.startWebLogin, request)

  override def finishWebLogin(request: WebTokenRequest): IO[ApiFailure, Token] =
    open(AngbandApi.finishWebLogin, request)

  override def me(token: String): IO[ApiFailure, Me] = secured(AngbandApi.me, token, ())

  override def users(token: String): IO[ApiFailure, List[User]] = secured(AngbandApi.users, token, ()).map(_.users)

  override def addUser(token: String, addition: UserAddition): IO[ApiFailure, User] =
    secured(AngbandApi.addUser, token, addition)

  private def open[I, O](endpoint: PublicEndpoint[I, Problem, O, Any], input: I): IO[ApiFailure, O] =
    send(interpreter.toRequest(endpoint, base)(input))

  private def secured[I, O](endpoint: Endpoint[String, I, Problem, O, Any], token: String, input: I) =
    send(interpreter.toSecureRequest(endpoint, base)(token)(input))

  private def send[O](request: Request[DecodeResult[Either[Problem, O]]]): IO[ApiFailure, O] =
    request
      .header("Angband-Client", s"angband-web/${config.version}")
      .readTimeout(AngbandClientLive.patience)
      .send(backend)
      .mapError(ApiFailure.NoAnswer(_))
      .flatMap { response =>
        response.body match
          case DecodeResult.Value(Right(answer)) => ZIO.succeed(answer)
          case DecodeResult.Value(Left(problem)) => ZIO.fail(ApiFailure.Refused(problem))
          // Not the body: it may hold a token.
          case _: DecodeResult.Failure =>
            ZIO.fail(ApiFailure.NoAnswer(RuntimeException(s"an answer we can't read, status ${response.code}")))
      }

object AngbandClientLive:
  /**
   * The API itself asks GitHub, during a login and an approval.
   */
  private val patience = scala.concurrent.duration.DurationInt(30).seconds

  val layer: RLayer[AngbandClientConfig, AngbandClient] =
    ZLayer.scoped {
      for
        config  <- ZIO.service[AngbandClientConfig]
        backend <- HttpClientZioBackend.scoped()
      yield AngbandClientLive(config, backend)
    }
