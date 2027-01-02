package dev.cheleb.angband.web.angbandapi

import sttp.capabilities.zio.ZioStreams
import sttp.client4.*
import sttp.client4.httpclient.zio.HttpClientZioBackend
import sttp.model.Uri
import sttp.model.sse.ServerSentEvent
import sttp.tapir.{DecodeResult, Endpoint, PublicEndpoint}
import sttp.tapir.client.sttp4.SttpClientInterpreter
import sttp.tapir.client.sttp4.stream.StreamSttpClientInterpreter
import sttp.tapir.ztapir.ZioServerSentEvents
import zio.*
import zio.json.*
import zio.stream.{Stream, ZPipeline, ZStream}

import java.net.http.HttpClient
import java.time.OffsetDateTime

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

  /**
   * The user's own: their default credentials, and their personal secrets. A
   * secret's value goes one way, to angband-api.
   */
  def putPreferences(token: String, preferences: Preferences): IO[ApiFailure, Preferences]
  def personalSecrets(token: String): IO[ApiFailure, List[PersonalSecret]]
  def storeSecret(token: String, name: String, value: String): IO[ApiFailure, PersonalSecret]
  def deleteSecret(token: String, name: String): IO[ApiFailure, Unit]
  def addUser(token: String, addition: UserAddition): IO[ApiFailure, User]
  def updateUser(token: String, id: java.util.UUID, state: NewUserState): IO[ApiFailure, User]
  def setFederated(token: String, id: java.util.UUID, owner: String, change: FederatedChange): IO[ApiFailure, User]
  def grantOrganization(token: String, id: java.util.UUID, owner: String): IO[ApiFailure, User]
  def revokeOrganization(token: String, id: java.util.UUID, owner: String): IO[ApiFailure, User]
  def agents(token: String): IO[ApiFailure, List[Agent]]
  def agent(token: String, name: String): IO[ApiFailure, Agent]

  /**
   * Starts it, or resumes a start: the steps, then the end of the stream once
   * the agent is up. Leaving it stops the start.
   */
  def startAgent(token: String, name: String, start: AgentStart): ZStream[Any, ApiFailure, String]
  def extendAgent(token: String, name: String, ttlSeconds: Int): IO[ApiFailure, OffsetDateTime]
  def stopAgent(token: String, name: String, keepWorkspace: Boolean): IO[ApiFailure, Unit]

  /**
   * The agent's decisions since then, and each new one, until the API ends the
   * stream. Running it opens the connection, and stopping it closes it.
   */
  def followDecisions(token: String, agent: String, since: Option[OffsetDateTime]): ZStream[Any, ApiFailure, Decision]

  def runs(token: String, owner: RunOwner): IO[ApiFailure, List[Run]]
  def run(token: String, owner: RunOwner, name: String): IO[ApiFailure, Run]
  def stopRun(token: String, name: String): IO[ApiFailure, Unit]

  /**
   * All the run has written, from its start, then what it writes, until it
   * ends. The API says nothing before the first byte.
   */
  def followOutput(token: String, owner: RunOwner, run: String): ZStream[Any, ApiFailure, String]

  def profiles(token: String): IO[ApiFailure, ProfileList]
  def declareProfile(token: String, name: String, declaration: ProfileDeclaration): IO[ApiFailure, Profile]
  def removeProfile(token: String, name: String): IO[ApiFailure, Unit]
  def providers(token: String): IO[ApiFailure, Providers]
  def credentials(token: String): IO[ApiFailure, List[CredentialProvider]]

  /**
   * Everyone's.
   */
  def repositories(token: String): IO[ApiFailure, List[DeclaredRepository]]
  def declareRepository(token: String, declaration: RepositoryDeclaration): IO[ApiFailure, DeclaredRepository]
  def updateRepository(
    token: String,
    owner: String,
    repo: String,
    triggers: RepositoryTriggers
  ): IO[ApiFailure, DeclaredRepository]
  def removeRepository(token: String, owner: String, repo: String): IO[ApiFailure, Unit]

  /**
   * Whose repositories Angband can work in, for any user.
   */
  def owners(token: String): IO[ApiFailure, OwnerList]

  /**
   * The repositories' names in one of them.
   */
  def ownerRepositories(token: String, owner: String): IO[ApiFailure, List[String]]

  /**
   * Whether the user may use a repository, as GitHub spells it: refused as a
   * start or a declaration would be. `profile` is an agent's.
   */
  def repositoryAccess(
    token: String,
    owner: String,
    repo: String,
    use: RepositoryUse,
    profile: Option[String]
  ): IO[ApiFailure, String]

  /**
   * The GitHub organizations Angband works in, and onboarding one through
   * GitHub's App manifest flow (an admin's, step 14e).
   */
  def organizations(token: String): IO[ApiFailure, List[Organization]]
  def startOrganization(token: String, start: OrganizationStart): IO[ApiFailure, OrganizationManifest]
  def finishOrganizationApp(token: String, owner: String, app: OrganizationApp): IO[ApiFailure, Organization]
  def setOrganizationInstallation(token: String, owner: String, id: String): IO[ApiFailure, Organization]
  def removeOrganization(token: String, owner: String): IO[ApiFailure, Unit]
  def deleteOrganizationKey(token: String, owner: String): IO[ApiFailure, Unit]

  /**
   * Someone who owns an organization onboards it, once an admin accepts
   * (plans/organization-requests.md).
   */
  def onboardings(token: String): IO[ApiFailure, List[Organization]]
  def approveOrganization(token: String, owner: String, user: java.util.UUID): IO[ApiFailure, Organization]
  def startOwnershipCheck(token: String, owner: String, request: WebLoginRequest): IO[ApiFailure, WebLogin]
  def finishOwnershipCheck(token: String, owner: String, request: WebTokenRequest): IO[ApiFailure, Ownership]
  def setOrganizationAnthropic(token: String, owner: String, name: Option[String]): IO[ApiFailure, Organization]
  def anthropicOrganizations(token: String): IO[ApiFailure, List[AnthropicOrganization]]
  def addAnthropicOrganization(token: String, add: AnthropicOrganizationNew): IO[ApiFailure, AnthropicOrganization]
  def removeAnthropicOrganization(token: String, name: String): IO[ApiFailure, Unit]
  def setOrganizationGoogle(token: String, owner: String, name: Option[String]): IO[ApiFailure, Organization]
  def googleCloudProjects(token: String): IO[ApiFailure, List[GoogleCloudProject]]
  def addGoogleCloudProject(token: String, add: GoogleCloudProjectNew): IO[ApiFailure, GoogleCloudProject]
  def removeGoogleCloudProject(token: String, name: String): IO[ApiFailure, Unit]
  def agentImages(token: String): IO[ApiFailure, AgentImageList]
  def addAgentImage(token: String, image: String): IO[ApiFailure, AgentImage]
  def inspectAgentImage(token: String, name: String): IO[ApiFailure, AgentImage]
  def removeAgentImage(token: String, name: String): IO[ApiFailure, Unit]

  /**
   * A command in an agent (api/exec.md), until the scope closes: then
   * angband-api ends it, as a closed terminal does.
   */
  def exec(token: String, agent: String, request: ExecRequest): ZIO[Scope, ApiFailure, ExecSession]

final case class AngbandClientConfig(baseUrl: Uri, version: String)

final class AngbandClientLive private (config: AngbandClientConfig, backend: Backend[Task]) extends AngbandClient:

  private val interpreter = SttpClientInterpreter()
  private val streaming   = StreamSttpClientInterpreter()
  private val base        = Some(config.baseUrl.addPath("v1"))
  private val client      = s"angband-web/${config.version}"

  override def startWebLogin(request: WebLoginRequest): IO[ApiFailure, WebLogin] =
    open(AngbandApi.startWebLogin, request)

  override def finishWebLogin(request: WebTokenRequest): IO[ApiFailure, Token] =
    open(AngbandApi.finishWebLogin, request)

  override def me(token: String): IO[ApiFailure, Me] = secured(AngbandApi.me, token, ())

  override def users(token: String): IO[ApiFailure, List[User]] = secured(AngbandApi.users, token, ()).map(_.users)

  override def putPreferences(token: String, preferences: Preferences): IO[ApiFailure, Preferences] =
    secured(AngbandApi.putPreferences, token, preferences)

  override def personalSecrets(token: String): IO[ApiFailure, List[PersonalSecret]] =
    secured(AngbandApi.personalSecrets, token, ()).map(_.secrets)

  override def storeSecret(token: String, name: String, value: String): IO[ApiFailure, PersonalSecret] =
    secured(AngbandApi.putSecret, token, (name, PersonalSecretValue(value)))

  override def deleteSecret(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.deleteSecret, token, name)

  override def addUser(token: String, addition: UserAddition): IO[ApiFailure, User] =
    secured(AngbandApi.addUser, token, addition)

  override def updateUser(token: String, id: java.util.UUID, state: NewUserState): IO[ApiFailure, User] =
    secured(AngbandApi.updateUser, token, (id, UserUpdate(state)))

  override def setFederated(
    token: String,
    id: java.util.UUID,
    owner: String,
    change: FederatedChange
  ): IO[ApiFailure, User] =
    secured(AngbandApi.setUserFederated, token, (id, owner, change))

  override def grantOrganization(token: String, id: java.util.UUID, owner: String): IO[ApiFailure, User] =
    secured(AngbandApi.grantUserOrganization, token, (id, owner))

  override def revokeOrganization(token: String, id: java.util.UUID, owner: String): IO[ApiFailure, User] =
    secured(AngbandApi.revokeUserOrganization, token, (id, owner))

  override def agents(token: String): IO[ApiFailure, List[Agent]] =
    secured(AngbandApi.agents, token, ()).map(_.agents)

  override def agent(token: String, name: String): IO[ApiFailure, Agent] = secured(AngbandApi.agent, token, name)

  override def runs(token: String, owner: RunOwner): IO[ApiFailure, List[Run]] =
    secured(AngbandApi.runs, token, owner).map(_.runs)

  override def run(token: String, owner: RunOwner, name: String): IO[ApiFailure, Run] =
    secured(AngbandApi.run, token, (name, owner))

  override def stopRun(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.stopRun, token, name, AngbandClientLive.stopping)

  override def extendAgent(token: String, name: String, ttlSeconds: Int): IO[ApiFailure, OffsetDateTime] =
    secured(AngbandApi.extendAgent, token, (name, Extension(ttlSeconds))).map(_.expiresAt)

  override def stopAgent(token: String, name: String, keepWorkspace: Boolean): IO[ApiFailure, Unit] =
    secured(AngbandApi.stopAgent, token, (name, keepWorkspace), AngbandClientLive.stopping)

  override def profiles(token: String): IO[ApiFailure, ProfileList] = secured(AngbandApi.profiles, token, ())

  override def declareProfile(token: String, name: String, declaration: ProfileDeclaration): IO[ApiFailure, Profile] =
    secured(AngbandApi.declareProfile, token, (name, declaration))

  override def removeProfile(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeProfile, token, name)

  override def providers(token: String): IO[ApiFailure, Providers] = secured(AngbandApi.providers, token, ())

  override def credentials(token: String): IO[ApiFailure, List[CredentialProvider]] =
    secured(AngbandApi.credentials, token, ()).map(_.providers)

  override def repositories(token: String): IO[ApiFailure, List[DeclaredRepository]] =
    secured(AngbandApi.repositories, token, ()).map(_.repositories)

  override def declareRepository(
    token: String,
    declaration: RepositoryDeclaration
  ): IO[ApiFailure, DeclaredRepository] = secured(AngbandApi.declareRepository, token, declaration)

  override def updateRepository(
    token: String,
    owner: String,
    repo: String,
    triggers: RepositoryTriggers
  ): IO[ApiFailure, DeclaredRepository] = secured(AngbandApi.updateRepository, token, (owner, repo, triggers))

  override def removeRepository(token: String, owner: String, repo: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeRepository, token, (owner, repo))

  override def owners(token: String): IO[ApiFailure, OwnerList] = secured(AngbandApi.owners, token, ())

  override def ownerRepositories(token: String, owner: String): IO[ApiFailure, List[String]] =
    secured(AngbandApi.ownerRepositories, token, owner).map(_.repositories)

  override def repositoryAccess(
    token: String,
    owner: String,
    repo: String,
    use: RepositoryUse,
    profile: Option[String]
  ): IO[ApiFailure, String] =
    secured(AngbandApi.repositoryAccess, token, (owner, repo, use, profile)).map(_.repository)

  override def organizations(token: String): IO[ApiFailure, List[Organization]] =
    secured(AngbandApi.organizations, token, ()).map(_.organizations)

  override def startOrganization(token: String, start: OrganizationStart): IO[ApiFailure, OrganizationManifest] =
    secured(AngbandApi.startOrganization, token, start)

  override def finishOrganizationApp(token: String, owner: String, app: OrganizationApp): IO[ApiFailure, Organization] =
    secured(AngbandApi.finishOrganizationApp, token, (owner, app))

  override def setOrganizationInstallation(token: String, owner: String, id: String): IO[ApiFailure, Organization] =
    secured(AngbandApi.setOrganizationInstallation, token, (owner, OrganizationInstallation(id)))

  override def removeOrganization(token: String, owner: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeOrganization, token, owner)

  override def deleteOrganizationKey(token: String, owner: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.deleteOrganizationKey, token, owner)

  override def onboardings(token: String): IO[ApiFailure, List[Organization]] =
    secured(AngbandApi.onboardings, token, ()).map(_.organizations)

  override def approveOrganization(
    token: String,
    owner: String,
    user: java.util.UUID
  ): IO[ApiFailure, Organization] =
    secured(AngbandApi.approveOrganization, token, (owner, OrganizationApproval(user)))

  override def startOwnershipCheck(token: String, owner: String, request: WebLoginRequest): IO[ApiFailure, WebLogin] =
    secured(AngbandApi.startOwnershipCheck, token, (owner, request))

  override def finishOwnershipCheck(
    token: String,
    owner: String,
    request: WebTokenRequest
  ): IO[ApiFailure, Ownership] =
    secured(AngbandApi.finishOwnershipCheck, token, (owner, request))

  override def setOrganizationAnthropic(
    token: String,
    owner: String,
    name: Option[String]
  ): IO[ApiFailure, Organization] =
    secured(AngbandApi.setOrganizationAnthropic, token, (owner, OrganizationAnthropic(name)))

  override def anthropicOrganizations(token: String): IO[ApiFailure, List[AnthropicOrganization]] =
    secured(AngbandApi.anthropicOrganizations, token, ()).map(_.anthropicOrganizations)

  override def addAnthropicOrganization(
    token: String,
    add: AnthropicOrganizationNew
  ): IO[ApiFailure, AnthropicOrganization] =
    secured(AngbandApi.addAnthropicOrganization, token, add)

  override def removeAnthropicOrganization(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeAnthropicOrganization, token, name)

  override def setOrganizationGoogle(
    token: String,
    owner: String,
    name: Option[String]
  ): IO[ApiFailure, Organization] =
    secured(AngbandApi.setOrganizationGoogle, token, (owner, OrganizationGoogle(name)))

  override def googleCloudProjects(token: String): IO[ApiFailure, List[GoogleCloudProject]] =
    secured(AngbandApi.googleCloudProjects, token, ()).map(_.googleCloudProjects)

  override def addGoogleCloudProject(
    token: String,
    add: GoogleCloudProjectNew
  ): IO[ApiFailure, GoogleCloudProject] =
    secured(AngbandApi.addGoogleCloudProject, token, add)

  override def removeGoogleCloudProject(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeGoogleCloudProject, token, name)

  override def agentImages(token: String): IO[ApiFailure, AgentImageList] =
    secured(AngbandApi.agentImages, token, ())

  override def addAgentImage(token: String, image: String): IO[ApiFailure, AgentImage] =
    secured(AngbandApi.addAgentImage, token, AgentImageNew(image))

  override def inspectAgentImage(token: String, name: String): IO[ApiFailure, AgentImage] =
    secured(AngbandApi.inspectAgentImage, token, name)

  override def removeAgentImage(token: String, name: String): IO[ApiFailure, Unit] =
    secured(AngbandApi.removeAgentImage, token, name)

  override def startAgent(token: String, name: String, start: AgentStart): ZStream[Any, ApiFailure, String] =
    eventsIn(stream(AngbandApi.followStart, token, (name, start), Some(AngbandClientLive.patience)))
      .mapZIO(event =>
        event.eventType match
          case Some(StartEvent.progress) => readEvent[Progress](event).map(step => Some(Some(step.message)))
          case Some(StartEvent.done)     => ZIO.some(None)
          case Some(StartEvent.error)    => readEvent[Problem](event).flatMap(p => ZIO.fail(ApiFailure.Refused(p)))
          case _                         => ZIO.none
      )
      .collectSome
      // Cut before it said how it ended, as when the API restarts.
      .concat(ZStream.fail(ApiFailure.NoAnswer(RuntimeException("the start's steps were cut"))))
      .collectWhileSome

  override def followDecisions(
    token: String,
    agent: String,
    since: Option[OffsetDateTime]
  ): ZStream[Any, ApiFailure, Decision] =
    decisionsIn(stream(AngbandApi.followDecisions, token, (agent, since, true), Some(AngbandClientLive.patience)))

  override def followOutput(token: String, owner: RunOwner, run: String): ZStream[Any, ApiFailure, String] =
    // A run that has written nothing has no answer either, for as long as it likes.
    stream(AngbandApi.followOutput, token, (run, owner, true), None)
      .via(ZPipeline.utf8Decode.mapError(ApiFailure.NoAnswer(_)))

  /**
   * An answer without an end. `patience` is for its start only: from Java 26 a
   * request's timeout covers its body.
   */
  private def stream[I](
    endpoint: Endpoint[String, I, Problem, Stream[Throwable, Byte], ZioStreams],
    token: String,
    input: I,
    patience: Option[scala.concurrent.duration.FiniteDuration]
  ): ZStream[Any, ApiFailure, Byte] =
    ZStream.unwrapScoped(
      for
        http  <- ownClient
        answer = streaming
                   .toSecureRequest[String, I, Problem, Stream[Throwable, Byte], ZioStreams](endpoint, base)
                   .apply(token)
                   .apply(input)
                   .header("Angband-Client", client)
                   .readTimeout(scala.concurrent.duration.Duration.Inf)
                   .send(HttpClientZioBackend.usingClient(http))
                   .mapError(ApiFailure.NoAnswer(_))
        started <- patience.fold(answer)(most =>
                     answer.timeoutFail(ApiFailure.NoAnswer(RuntimeException("no answer in time")))(
                       Duration.fromScala(most)
                     )
                   )
        bytes <- read(started)
      yield bytes.mapError(ApiFailure.NoAnswer(_))
    )

  /**
   * A client for one stream, shut down with it. With the shared one, a stream
   * left while it was being opened stayed open for ever: its answer arrived
   * once nobody was there to read it, or to close it.
   */
  private val ownClient: URIO[Scope, HttpClient] =
    ZIO.acquireRelease(
      ZIO.succeed(
        HttpClient.newBuilder().connectTimeout(Duration.fromScala(AngbandClientLive.patience)).build()
      )
    )(http => ZIO.succeed(http.shutdownNow()))

  override def exec(token: String, agent: String, request: ExecRequest): ZIO[Scope, ApiFailure, ExecSession] =
    for
      http    <- ownClient
      waiting <- ZIO.acquireRelease(Queue.bounded[ExecEvent](Exec.waiting))(_.shutdown)
      runtime <- ZIO.runtime[Any]
      opening  = http
                  .newWebSocketBuilder()
                  .header("Authorization", s"Bearer $token")
                  .header("Angband-Client", client)
                  .subprotocols(Exec.protocol)
                  .connectTimeout(java.time.Duration.ofSeconds(AngbandClientLive.patience.toSeconds))
                  .buildAsync(execAddress(agent, request), ExecListener(waiting, runtime))
      ws <- ZIO
              .fromCompletionStage(opening)
              .mapError(AngbandClientLive.refusedExec)
              .timeoutFail(ApiFailure.NoAnswer(RuntimeException("no answer in time")))(
                Duration.fromScala(AngbandClientLive.patience)
              )
      _ <- ZIO.addFinalizer(ZIO.succeed(ws.abort()))
      _ <- ZIO
             .fail(ApiFailure.NoAnswer(RuntimeException(s"angband-api didn't answer with ${Exec.protocol}")))
             .when(ws.getSubprotocol != Exec.protocol)
    yield new ExecSession:
      val events: ZStream[Any, Nothing, ExecEvent] =
        ZStream.fromQueue(waiting).takeUntil {
          case _: ExecEvent.Frame => false
          case _                  => true
        }
      def send(frame: Chunk[Byte]): Task[Unit] =
        ZIO.fromCompletionStage(ws.sendBinary(java.nio.ByteBuffer.wrap(frame.toArray), true)).unit

  private def execAddress(agent: String, request: ExecRequest): java.net.URI =
    val what = request.what match
      case ExecWhat.Harness        => List("harness" -> "true")
      case ExecWhat.Command(words) => words.map("command" -> _)
    val params =
      what ++
        List("tty" -> request.tty.toString, "stdin" -> request.stdin.toString) ++
        request.cols.map("cols" -> _.toString) ++ request.rows.map("rows" -> _.toString)
    val http = config.baseUrl.addPath("v1", "agents", agent, "exec").addParams(params*)
    http.scheme(if http.scheme.contains("https") then "wss" else "ws").toJavaUri

  private def decisionsIn(events: Stream[ApiFailure, Byte]): ZStream[Any, ApiFailure, Decision] =
    eventsIn(events).filter(_.eventType.contains(DecisionEvent.decision)).mapZIO(readEvent[Decision])

  private def eventsIn(bytes: Stream[ApiFailure, Byte]): ZStream[Any, ApiFailure, ServerSentEvent] =
    ZioServerSentEvents
      .parseBytesToSSE(bytes)
      .mapError {
        case failure: ApiFailure => failure
        case other               => ApiFailure.NoAnswer(other)
      }

  private def readEvent[A: JsonDecoder](event: ServerSentEvent): IO[ApiFailure, A] =
    ZIO
      .fromEither(event.data.getOrElse("").fromJson[A])
      .mapError(_ => ApiFailure.NoAnswer(RuntimeException("an event we can't read")))

  private def open[I, O](endpoint: PublicEndpoint[I, Problem, O, Any], input: I): IO[ApiFailure, O] =
    send(interpreter.toRequest(endpoint, base)(input))

  private def secured[I, O](endpoint: Endpoint[String, I, Problem, O, Any], token: String, input: I) =
    send(interpreter.toSecureRequest(endpoint, base)(token)(input))

  private def secured[I, O](
    endpoint: Endpoint[String, I, Problem, O, Any],
    token: String,
    input: I,
    patience: scala.concurrent.duration.FiniteDuration
  ) = send(interpreter.toSecureRequest(endpoint, base)(token)(input), patience)

  private def send[O](
    request: Request[DecodeResult[Either[Problem, O]]],
    patience: scala.concurrent.duration.FiniteDuration = AngbandClientLive.patience
  ): IO[ApiFailure, O] =
    request
      .header("Angband-Client", client)
      .readTimeout(patience)
      .send(backend)
      .mapError(ApiFailure.NoAnswer(_))
      .flatMap(read)

  private def read[O](response: Response[DecodeResult[Either[Problem, O]]]): IO[ApiFailure, O] =
    response.body match
      case DecodeResult.Value(Right(answer)) => ZIO.succeed(answer)
      case DecodeResult.Value(Left(problem)) => ZIO.fail(ApiFailure.Refused(problem))
      // Not the body: it may hold a token.
      case _: DecodeResult.Failure =>
        ZIO.fail(ApiFailure.NoAnswer(RuntimeException(s"an answer we can't read, status ${response.code}")))

object AngbandClientLive:
  /**
   * The API itself asks GitHub, during a login and an approval.
   */
  private val patience = scala.concurrent.duration.DurationInt(30).seconds

  /**
   * The API answers once the grant is gone, and waits a minute for that.
   */
  private val stopping = scala.concurrent.duration.DurationInt(90).seconds

  /**
   * The JDK says how a WebSocket's opening was refused by its status only: the
   * problem's body is lost. The terminal asks for the agent first, which has
   * it.
   */
  private def refusedExec(failure: Throwable): ApiFailure =
    val cause = failure match
      case e: java.util.concurrent.CompletionException if e.getCause != null => e.getCause
      case e                                                                 => e
    cause match
      case refused: java.net.http.WebSocketHandshakeException =>
        val status        = refused.getResponse.statusCode
        val (code, title) = status match
          case 400 => ("invalid", "angband-api refused the command")
          case 401 => ("unauthenticated", "Your session with angband-api is over")
          case 403 => ("forbidden", "angband-api refused the terminal")
          case 404 => ("not_found", "No agent of that name")
          case 409 => ("conflict", "angband-api refused the terminal: the agent isn't as it was")
          case _   => ("unavailable", s"angband-api refused the terminal ($status)")
        ApiFailure.Refused(Problem(title, status, code))
      case other => ApiFailure.NoAnswer(other)

  val layer: RLayer[AngbandClientConfig, AngbandClient] =
    ZLayer.scoped {
      for
        config  <- ZIO.service[AngbandClientConfig]
        backend <- HttpClientZioBackend.scoped()
      yield AngbandClientLive(config, backend)
    }
