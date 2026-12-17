package dev.cheleb.angband.web.angbandapi

import sttp.capabilities.zio.ZioStreams
import sttp.model.MediaType
import sttp.tapir.*
import sttp.tapir.json.zio.*
import zio.json.JsonCodec
import zio.stream.Stream

import java.nio.charset.StandardCharsets.UTF_8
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

  val agents: Endpoint[String, Unit, Problem, AgentList, Any] =
    secured.get.in("agents").out(jsonBody[AgentList])

  val agent: Endpoint[String, String, Problem, Agent, Any] =
    secured.get.in("agents" / path[String]("agent")).out(jsonBody[Agent])

  /**
   * Not called: it's here for the check, which can't read a stream. The events
   * of `followDecisions` hold the same `Decision`.
   */
  val decisions: Endpoint[String, (String, Option[OffsetDateTime]), Problem, DecisionList, Any] =
    secured.get
      .in("agents" / path[String]("agent") / "decisions")
      .in(query[Option[OffsetDateTime]]("since"))
      .out(jsonBody[DecisionList])

  /**
   * The same operation with `follow`: the decisions since then, and each new
   * one, as server-sent events. Outside `all`, as a stream.
   */
  val followDecisions
    : Endpoint[String, (String, Option[OffsetDateTime], Boolean), Problem, Stream[Throwable, Byte], ZioStreams] =
    secured.get
      .in("agents" / path[String]("agent") / "decisions")
      .in(query[Option[OffsetDateTime]]("since"))
      .in(query[Boolean]("follow"))
      .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))

  private val owner = query[RunOwner]("owner")

  val runs: Endpoint[String, RunOwner, Problem, RunList, Any] =
    secured.get.in("runs").in(owner).out(jsonBody[RunList])

  val run: Endpoint[String, (String, RunOwner), Problem, Run, Any] =
    secured.get.in("runs" / path[String]("run")).in(owner).out(jsonBody[Run])

  /**
   * Not called, like `decisions`: here for the check.
   */
  val output: Endpoint[String, (String, RunOwner), Problem, String, Any] =
    secured.get.in("runs" / path[String]("run") / "output").in(owner).out(stringBody)

  /**
   * The same operation with `follow`: all the run has written, then what it
   * writes, until it ends. Nothing is answered before the run's first byte.
   */
  val followOutput: Endpoint[String, (String, RunOwner, Boolean), Problem, Stream[Throwable, Byte], ZioStreams] =
    secured.get
      .in("runs" / path[String]("run") / "output")
      .in(owner)
      .in(query[Boolean]("follow"))
      .out(streamTextBody(ZioStreams)(CodecFormat.TextPlain(), Some(UTF_8)))

  val all: List[AnyEndpoint] =
    List(info, startWebLogin, finishWebLogin, me, users, addUser, agents, agent, decisions, runs, run, output)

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

final case class AgentList(agents: List[Agent]) derives JsonCodec, Schema

/**
 * The states stay text, here and below.
 */
final case class Agent(
  name: String,
  repository: String,
  state: String,
  detail: Option[String],
  grant: Grant,
  workspace: Workspace
) derives JsonCodec,
      Schema

final case class Grant(state: String, reason: Option[String], expiresAt: Option[OffsetDateTime])
    derives JsonCodec,
      Schema

final case class Workspace(state: String) derives JsonCodec, Schema

final case class DecisionList(decisions: List[Decision]) derives JsonCodec, Schema

/**
 * One request an agent made, and the gateway's verdict.
 */
final case class Decision(
  time: OffsetDateTime,
  verdict: String,
  method: String,
  host: String,
  path: String,
  secrets: Option[List[String]] = None,
  reason: Option[String] = None,
  detail: Option[String] = None,
  leak: Option[Boolean] = None
) derives JsonCodec,
      Schema

/**
 * Whose runs are asked for. The organization's are for Angband's admins.
 */
enum RunOwner:
  case Me, Organization

object RunOwner:
  given Codec[String, RunOwner, CodecFormat.TextPlain] =
    Codec.derivedEnumeration[String, RunOwner](
      word => RunOwner.values.find(_.toString.toLowerCase == word),
      _.toString.toLowerCase
    )

final case class RunList(runs: List[Run]) derives JsonCodec, Schema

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
      Schema

final case class RunTrigger(label: String, issue: Int) derives JsonCodec, Schema

object DecisionEvent:
  val decision = "decision"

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
