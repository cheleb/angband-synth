package dev.cheleb.angband.web.angbandapi

import sttp.model.MediaType
import sttp.tapir.*
import sttp.tapir.json.zio.*
import zio.json.JsonCodec

import java.time.OffsetDateTime
import java.util.UUID

/**
 * angband-api's operations, as this backend calls them. Written by hand from
 * `api/openapi.yaml`, the source of truth, whose paths are under `/v1`.
 * `AngbandApiContractSpec` fails when the two disagree: it checks everything in
 * `all`, so add each new endpoint there.
 */
object AngbandApi:

  private val base: PublicEndpoint[Unit, Problem, Unit, Any] = endpoint.errorOut(Problem.body)

  private val secured: Endpoint[String, Unit, Problem, Unit, Any] = base.securityIn(auth.bearer[String]())

  val info: PublicEndpoint[Unit, Problem, Info, Any] =
    base.get.in("info").out(jsonBody[Info])

  val startWebLogin: PublicEndpoint[WebLoginRequest, Problem, WebLogin, Any] =
    base.post.in("login" / "web").in(jsonBody[WebLoginRequest]).out(jsonBody[WebLogin])

  val finishWebLogin: PublicEndpoint[WebTokenRequest, Problem, Token, Any] =
    base.post.in("login" / "web" / "token").in(jsonBody[WebTokenRequest]).out(jsonBody[Token])

  val me: Endpoint[String, Unit, Problem, Me, Any] =
    secured.get.in("me").out(jsonBody[Me])

  val users: Endpoint[String, Unit, Problem, UserList, Any] =
    secured.get.in("users").out(jsonBody[UserList])

  val addUser: Endpoint[String, UserAddition, Problem, User, Any] =
    secured.post.in("users").in(jsonBody[UserAddition]).out(jsonBody[User])

  val all: List[AnyEndpoint] = List(info, startWebLogin, finishWebLogin, me, users, addUser)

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

final case class WebLoginRequest(state: String, codeChallenge: String) derives JsonCodec, Schema

final case class WebLogin(authorizationUrl: String) derives JsonCodec, Schema

final case class WebTokenRequest(code: String, codeVerifier: String) derives JsonCodec, Schema

final case class Token(token: String, expiresAt: OffsetDateTime, user: Me) derives JsonCodec, Schema:
  override def toString: String = s"Token(<hidden>, $expiresAt, $user)"

/**
 * `state` stays text, like every value that may grow.
 */
final case class Me(id: UUID, github: String, state: String) derives JsonCodec, Schema

final case class User(id: UUID, github: String, githubId: Long, state: String) derives JsonCodec, Schema

final case class UserList(users: List[User]) derives JsonCodec, Schema

final case class UserAddition(github: String, githubId: Option[Long]) derives JsonCodec, Schema

final case class GitHubAccount(github: String, githubId: Long) derives JsonCodec, Schema

object UserState:
  val active    = "active"
  val pending   = "pending"
  val suspended = "suspended"

/**
 * RFC 9457. `code` is what to act on; it stays text, as codes are added.
 * `account` comes with `not_a_user`: the GitHub account that logged in.
 */
final case class Problem(
  title: String,
  status: Int,
  code: String,
  detail: Option[String] = None,
  account: Option[GitHubAccount] = None
) derives JsonCodec,
      Schema

object Problem:

  private final case class ProblemJson() extends CodecFormat:
    override val mediaType: MediaType = MediaType("application", "problem+json")

  val body: EndpointIO.Body[String, Problem] = stringBodyUtf8AnyFormat(zioCodec[Problem].format(ProblemJson()))
