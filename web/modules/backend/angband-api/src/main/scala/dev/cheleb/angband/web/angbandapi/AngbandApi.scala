package dev.cheleb.angband.web.angbandapi

import sttp.capabilities.zio.ZioStreams
import sttp.model.{MediaType, StatusCode}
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

  /**
   * `active` or `suspended`, the API's `UserUpdate`.
   */
  val updateUser: Endpoint[String, (UUID, UserUpdate), Problem, User, Any] =
    secured.patch.in("users" / path[UUID]("user")).in(jsonBody[UserUpdate]).out(jsonBody[User])

  /**
   * The organization's Claude and Gemini access for a user in one GitHub
   * organization (step 15): agents, runs, both, or neither (taken back).
   */
  val setUserFederated: Endpoint[String, (UUID, String, FederatedChange), Problem, User, Any] =
    secured.put
      .in("users" / path[UUID]("user") / "federated" / path[String]("owner"))
      .in(jsonBody[FederatedChange])
      .out(jsonBody[User])

  private val userOrganization =
    "users" / path[UUID]("user") / "organizations" / path[String]("owner")

  /**
   * A GitHub organization a user may work in (plans/granted-organizations.md).
   * Taken back, their Claude and Gemini access there goes with it.
   */
  val grantUserOrganization: Endpoint[String, (UUID, String), Problem, User, Any] =
    secured.put.in(userOrganization).out(jsonBody[User])

  val revokeUserOrganization: Endpoint[String, (UUID, String), Problem, User, Any] =
    secured.delete.in(userOrganization).out(jsonBody[User])

  val agents: Endpoint[String, Unit, Problem, AgentList, Any] =
    secured.get.in("agents").out(jsonBody[AgentList])

  val agent: Endpoint[String, String, Problem, Agent, Any] =
    secured.get.in("agents" / path[String]("agent")).out(jsonBody[Agent])

  /**
   * Not called: it's here for the check, like `decisions`. The `done` event of
   * `followStart` holds the same `Agent`.
   */
  val startAgent: Endpoint[String, (String, AgentStart), Problem, Agent, Any] =
    secured.put.in("agents" / path[String]("agent")).in(jsonBody[AgentStart]).out(jsonBody[Agent])

  /**
   * The same operation, its steps as server-sent events (`StartEvent`). It
   * stops when we leave, and asking again resumes it. Outside `all`, as a
   * stream.
   */
  val followStart: Endpoint[String, (String, AgentStart), Problem, Stream[Throwable, Byte], ZioStreams] =
    secured.put
      .in("agents" / path[String]("agent"))
      .in(header("Accept", MediaType.TextEventStream.toString))
      .in(jsonBody[AgentStart])
      .out(streamTextBody(ZioStreams)(CodecFormat.TextEventStream(), Some(UTF_8)))

  val extendAgent: Endpoint[String, (String, Extension), Problem, Expiry, Any] =
    secured.post.in("agents" / path[String]("agent") / "extend").in(jsonBody[Extension]).out(jsonBody[Expiry])

  val stopAgent: Endpoint[String, (String, Boolean), Problem, Unit, Any] =
    secured.delete
      .in("agents" / path[String]("agent"))
      .in(query[Boolean]("keepWorkspace"))
      .out(statusCode(StatusCode.NoContent))

  /**
   * Not called with Tapir: `AngbandClient.exec` opens it with the JDK's
   * WebSocket, which waits for its reader (api/exec.md). It's here for the
   * check: the parameters' names.
   */
  val exec: Endpoint[
    String,
    (String, List[String], Option[Boolean], Option[Boolean], Option[Int], Option[Int]),
    Problem,
    Unit,
    Any
  ] =
    secured.get
      .in("agents" / path[String]("agent") / "exec")
      // Required: Tapir takes a list for optional, as it may be empty.
      .in(query[List[String]]("command").validate(Validator.minSize(1)).schema(_.copy(isOptional = false)))
      .in(query[Option[Boolean]]("tty"))
      .in(query[Option[Boolean]]("stdin"))
      .in(query[Option[Int]]("cols"))
      .in(query[Option[Int]]("rows"))
      .out(statusCode(StatusCode.SwitchingProtocols))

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
   * Stops it, or removes one that is over. The user's own only.
   */
  val stopRun: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in("runs" / path[String]("run")).out(statusCode(StatusCode.NoContent))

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

  val putPreferences: Endpoint[String, Preferences, Problem, Preferences, Any] =
    secured.put.in("me" / "preferences").in(jsonBody[Preferences]).out(jsonBody[Preferences])

  val personalSecrets: Endpoint[String, Unit, Problem, PersonalSecretList, Any] =
    secured.get.in("me" / "secrets").out(jsonBody[PersonalSecretList])

  private val personalSecret = "me" / "secrets" / path[String]("secret")

  val putSecret: Endpoint[String, (String, PersonalSecretValue), Problem, PersonalSecret, Any] =
    secured.put.in(personalSecret).in(jsonBody[PersonalSecretValue]).out(jsonBody[PersonalSecret])

  val deleteSecret: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in(personalSecret).out(statusCode(StatusCode.NoContent))

  val profiles: Endpoint[String, Unit, Problem, ProfileList, Any] =
    secured.get.in("profiles").out(jsonBody[ProfileList])

  private val profile = "profiles" / path[String]("profile")

  val declareProfile: Endpoint[String, (String, ProfileDeclaration), Problem, Profile, Any] =
    secured.put.in(profile).in(jsonBody[ProfileDeclaration]).out(jsonBody[Profile])

  val removeProfile: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in(profile).out(statusCode(StatusCode.NoContent))

  val providers: Endpoint[String, Unit, Problem, Providers, Any] =
    secured.get.in("providers").out(jsonBody[Providers])

  val credentials: Endpoint[String, Unit, Problem, CredentialProviderList, Any] =
    secured.get.in("credentials").out(jsonBody[CredentialProviderList])

  val repositories: Endpoint[String, Unit, Problem, DeclaredRepositoryList, Any] =
    secured.get.in("repositories").out(jsonBody[DeclaredRepositoryList])

  val declareRepository: Endpoint[String, RepositoryDeclaration, Problem, DeclaredRepository, Any] =
    secured.post
      .in("repositories")
      .in(jsonBody[RepositoryDeclaration])
      .out(statusCode(StatusCode.Created))
      .out(jsonBody[DeclaredRepository])

  private val repository = "repositories" / path[String]("owner") / path[String]("repo")

  val updateRepository: Endpoint[String, (String, String, RepositoryTriggers), Problem, DeclaredRepository, Any] =
    secured.put.in(repository).in(jsonBody[RepositoryTriggers]).out(jsonBody[DeclaredRepository])

  val removeRepository: Endpoint[String, (String, String), Problem, Unit, Any] =
    secured.delete.in(repository).out(statusCode(StatusCode.NoContent))

  val owners: Endpoint[String, Unit, Problem, OwnerList, Any] =
    secured.get.in("owners").out(jsonBody[OwnerList])

  private val repositoriesOf = "owners" / path[String]("owner") / "repositories"

  val ownerRepositories: Endpoint[String, String, Problem, OwnerRepositoryList, Any] =
    secured.get.in(repositoriesOf).out(jsonBody[OwnerRepositoryList])

  val repositoryAccess
    : Endpoint[String, (String, String, RepositoryUse, Option[String]), Problem, RepositoryAccess, Any] =
    secured.get
      .in(repositoriesOf / path[String]("repo") / "access")
      .in(query[RepositoryUse]("use"))
      .in(query[Option[String]]("profile"))
      .out(jsonBody[RepositoryAccess])

  val organizations: Endpoint[String, Unit, Problem, OrganizationList, Any] =
    secured.get.in("organizations").out(jsonBody[OrganizationList])

  val startOrganization: Endpoint[String, OrganizationStart, Problem, OrganizationManifest, Any] =
    secured.post.in("organizations").in(jsonBody[OrganizationStart]).out(jsonBody[OrganizationManifest])

  private val organization = "organizations" / path[String]("owner")

  val finishOrganizationApp: Endpoint[String, (String, OrganizationApp), Problem, Organization, Any] =
    secured.post
      .in(organization / "app")
      .in(jsonBody[OrganizationApp])
      .out(statusCode(StatusCode.Created))
      .out(jsonBody[Organization])

  val setOrganizationInstallation: Endpoint[String, (String, OrganizationInstallation), Problem, Organization, Any] =
    secured.put.in(organization / "installation").in(jsonBody[OrganizationInstallation]).out(jsonBody[Organization])

  val removeOrganization: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in(organization).out(statusCode(StatusCode.NoContent))

  /**
   * Its App's key, once it's removed.
   */
  val deleteOrganizationKey: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in(organization / "key").out(statusCode(StatusCode.NoContent))

  /**
   * What an admin accepted the caller to onboard.
   */
  val onboardings: Endpoint[String, Unit, Problem, OrganizationList, Any] =
    secured.get.in("me" / "onboardings").out(jsonBody[OrganizationList])

  /**
   * Accepting someone as an organization's onboarder (an admin's).
   */
  val approveOrganization: Endpoint[String, (String, OrganizationApproval), Problem, Organization, Any] =
    secured.put.in(organization / "approval").in(jsonBody[OrganizationApproval]).out(jsonBody[Organization])

  /**
   * Whether the caller owns an organization on GitHub: as the web login, with
   * one more consent.
   */
  val startOwnershipCheck: Endpoint[String, (String, WebLoginRequest), Problem, WebLogin, Any] =
    secured.post.in(organization / "ownership").in(jsonBody[WebLoginRequest]).out(jsonBody[WebLogin])

  val finishOwnershipCheck: Endpoint[String, (String, WebTokenRequest), Problem, Ownership, Any] =
    secured.post.in(organization / "ownership" / "answer").in(jsonBody[WebTokenRequest]).out(jsonBody[Ownership])

  val setOrganizationAnthropic: Endpoint[String, (String, OrganizationAnthropic), Problem, Organization, Any] =
    secured.put.in(organization / "anthropic").in(jsonBody[OrganizationAnthropic]).out(jsonBody[Organization])

  val anthropicOrganizations: Endpoint[String, Unit, Problem, AnthropicOrganizationList, Any] =
    secured.get.in("anthropic-organizations").out(jsonBody[AnthropicOrganizationList])

  val addAnthropicOrganization: Endpoint[String, AnthropicOrganizationNew, Problem, AnthropicOrganization, Any] =
    secured.post
      .in("anthropic-organizations")
      .in(jsonBody[AnthropicOrganizationNew])
      .out(statusCode(StatusCode.Created))
      .out(jsonBody[AnthropicOrganization])

  val removeAnthropicOrganization: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in("anthropic-organizations" / path[String]("name")).out(statusCode(StatusCode.NoContent))

  val setOrganizationGoogle: Endpoint[String, (String, OrganizationGoogle), Problem, Organization, Any] =
    secured.put.in(organization / "google").in(jsonBody[OrganizationGoogle]).out(jsonBody[Organization])

  val googleCloudProjects: Endpoint[String, Unit, Problem, GoogleCloudProjectList, Any] =
    secured.get.in("google-cloud-projects").out(jsonBody[GoogleCloudProjectList])

  val addGoogleCloudProject: Endpoint[String, GoogleCloudProjectNew, Problem, GoogleCloudProject, Any] =
    secured.post
      .in("google-cloud-projects")
      .in(jsonBody[GoogleCloudProjectNew])
      .out(statusCode(StatusCode.Created))
      .out(jsonBody[GoogleCloudProject])

  val removeGoogleCloudProject: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in("google-cloud-projects" / path[String]("name")).out(statusCode(StatusCode.NoContent))

  private val agentImage = "agent-images" / path[String]("name")

  val agentImages: Endpoint[String, Unit, Problem, AgentImageList, Any] =
    secured.get.in("agent-images").out(jsonBody[AgentImageList])

  val addAgentImage: Endpoint[String, AgentImageNew, Problem, AgentImage, Any] =
    secured.post
      .in("agent-images")
      .in(jsonBody[AgentImageNew])
      .out(statusCode(StatusCode.Created))
      .out(jsonBody[AgentImage])

  val inspectAgentImage: Endpoint[String, String, Problem, AgentImage, Any] =
    secured.post.in(agentImage / "inspect").out(jsonBody[AgentImage])

  val removeAgentImage: Endpoint[String, String, Problem, Unit, Any] =
    secured.delete.in(agentImage).out(statusCode(StatusCode.NoContent))

  val all: List[AnyEndpoint] = List(
    exec,
    info,
    startWebLogin,
    finishWebLogin,
    me,
    putPreferences,
    personalSecrets,
    putSecret,
    deleteSecret,
    users,
    addUser,
    updateUser,
    setUserFederated,
    grantUserOrganization,
    revokeUserOrganization,
    agents,
    agent,
    startAgent,
    extendAgent,
    stopAgent,
    decisions,
    runs,
    run,
    stopRun,
    output,
    profiles,
    declareProfile,
    removeProfile,
    providers,
    credentials,
    repositories,
    declareRepository,
    updateRepository,
    removeRepository,
    owners,
    ownerRepositories,
    repositoryAccess,
    organizations,
    startOrganization,
    finishOrganizationApp,
    setOrganizationInstallation,
    removeOrganization,
    deleteOrganizationKey,
    onboardings,
    approveOrganization,
    startOwnershipCheck,
    finishOwnershipCheck,
    setOrganizationAnthropic,
    anthropicOrganizations,
    addAnthropicOrganization,
    removeAnthropicOrganization,
    setOrganizationGoogle,
    googleCloudProjects,
    addGoogleCloudProject,
    removeGoogleCloudProject,
    agentImages,
    addAgentImage,
    inspectAgentImage,
    removeAgentImage
  )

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
final case class Me(
  id: UUID,
  github: String,
  state: String,
  preferences: Preferences,
  federated: List[FederatedGrant] = Nil,
  organizations: List[String] = Nil
) derives JsonCodec,
      Schema

/**
 * Provider → the user's own default choice. A provider that isn't here gets the
 * cluster's.
 */
final case class Preferences(credentials: Map[String, String]) derives JsonCodec, Schema

/**
 * A personal secret, by name: angband-api never gives a value back.
 * `updatedAt`: when the user stored theirs, if they did.
 */
final case class PersonalSecret(name: String, updatedAt: Option[OffsetDateTime]) derives JsonCodec, Schema

final case class PersonalSecretList(secrets: List[PersonalSecret]) derives JsonCodec, Schema

/**
 * On its way to angband-api only: nothing prints it.
 */
final case class PersonalSecretValue(value: String) derives JsonCodec, Schema:
  override def toString: String = "PersonalSecretValue(<hidden>)"

final case class User(
  id: UUID,
  github: String,
  githubId: Long,
  state: String,
  federated: List[FederatedGrant] = Nil,
  organizations: List[String] = Nil,
  createdAt: Option[OffsetDateTime] = None // the API's, always: we don't read it
) derives JsonCodec,
      Schema

/**
 * The organization's Claude and Gemini access an admin granted a user in one
 * GitHub organization (its login, lower-cased).
 */
final case class FederatedGrant(owner: String, agents: Boolean, runs: Boolean) derives JsonCodec, Schema

final case class FederatedChange(agents: Boolean, runs: Boolean) derives JsonCodec, Schema

final case class UserList(users: List[User]) derives JsonCodec, Schema

/**
 * A GitHub organization Angband works in (step 14e). `state` stays text
 * (`ready`, `installing`, `checking`, `refused`, `approved`, `expired`): the
 * API may add some. `managed`: onboarded through the API, which may change or
 * remove it. `onboarder`: the user accepted to onboard it, until `expiresAt` to
 * make its App.
 */
final case class Organization(
  owner: String,
  managed: Boolean,
  state: String,
  detail: Option[String] = None,
  app: Option[String] = None,
  installationId: Option[String] = None,
  installUrl: Option[String] = None,
  anthropic: Option[AnthropicLink] = None,
  google: Option[GoogleLink] = None,
  onboarder: Option[UUID] = None,
  expiresAt: Option[OffsetDateTime] = None
) derives JsonCodec,
      Schema

/**
 * Where an organization's Claude access comes from (step 16c): `state` stays
 * text (`none`, `ready`, `checking`, `refused`, `missing`); absent for an old
 * catalog's own installation (step 17).
 */
final case class AnthropicLink(name: Option[String] = None, state: String, detail: Option[String] = None)
    derives JsonCodec,
      Schema

/**
 * An Anthropic organization, by name: `state` stays text (`ready`, `checking`,
 * `refused`). `managed`: added through angband-api, which may remove it;
 * `linkedBy`: the organizations linked to it (step 17e).
 */
final case class AnthropicOrganization(
  name: String,
  state: String,
  managed: Boolean = false,
  linkedBy: List[String] = Nil,
  detail: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * An Anthropic organization an admin adds: its name, Angband's, and its IDs,
 * from its Anthropic Console (step 17e). Never read back.
 */
final case class AnthropicOrganizationNew(
  name: String,
  organizationId: String,
  federationRuleId: String,
  workspaceId: Option[String] = None,
  serviceAccountId: Option[String] = None
) derives JsonCodec,
      Schema

final case class AnthropicOrganizationList(anthropicOrganizations: List[AnthropicOrganization])
    derives JsonCodec,
      Schema

/**
 * The Anthropic organization to link to; `None` (left out): none.
 */
final case class OrganizationAnthropic(name: Option[String]) derives JsonCodec, Schema

/**
 * Where an organization's Gemini access comes from (step 18e): as
 * `AnthropicLink`.
 */
final case class GoogleLink(name: Option[String] = None, state: String, detail: Option[String] = None)
    derives JsonCodec,
      Schema

/**
 * A Google Cloud project, by Angband's name for it: as `AnthropicOrganization`.
 */
final case class GoogleCloudProject(
  name: String,
  state: String,
  managed: Boolean = false,
  linkedBy: List[String] = Nil,
  detail: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * A Google Cloud project an admin adds: its name, Angband's, and its IDs. Never
 * read back.
 */
final case class GoogleCloudProjectNew(
  name: String,
  projectId: String,
  projectNumber: String,
  pool: String,
  provider: String
) derives JsonCodec,
      Schema

final case class GoogleCloudProjectList(googleCloudProjects: List[GoogleCloudProject]) derives JsonCodec, Schema

/**
 * The Google Cloud project to link to; `None` (left out): none.
 */
final case class OrganizationGoogle(name: Option[String]) derives JsonCodec, Schema

/**
 * An image agents may run (plans/agent-image-list.md). `harnesses`: what its
 * last inspection found in it.
 */
final case class AgentImage(
  name: String,
  image: String,
  managed: Boolean,
  state: String,
  detail: Option[String] = None,
  contract: Option[Int] = None,
  harnesses: Option[List[String]] = None,
  digest: Option[String] = None,
  inspectedAt: Option[OffsetDateTime] = None,
  profiles: List[String] = Nil
) derives JsonCodec,
      Schema

final case class AgentImageNew(image: String) derives JsonCodec, Schema

/**
 * An image profiles name that isn't in the list.
 */
final case class UnlistedImage(image: String, profiles: List[String]) derives JsonCodec, Schema

/**
 * `enforced`: agents start on these images only.
 */
final case class AgentImageList(images: List[AgentImage], unlisted: List[UnlistedImage], enforced: Boolean)
    derives JsonCodec,
      Schema

/**
 * The organizations a repository's owner may be, for any user. `others`: one it
 * doesn't list may do too.
 */
final case class OwnerList(owners: List[String], others: Boolean) derives JsonCodec, Schema

/**
 * The names of the repositories Angband's GitHub App reaches there, without
 * their owner.
 */
final case class OwnerRepositoryList(repositories: List[String]) derives JsonCodec, Schema

/**
 * owner/repo, as GitHub spells it.
 */
final case class RepositoryAccess(repository: String) derives JsonCodec, Schema

/**
 * What a repository is chosen for.
 */
enum RepositoryUse:
  case Agent, Declaration

object RepositoryUse:
  given Codec[String, RepositoryUse, CodecFormat.TextPlain] =
    Codec.derivedEnumeration[String, RepositoryUse](
      word => RepositoryUse.values.find(_.toString.toLowerCase == word),
      _.toString.toLowerCase
    )

final case class OrganizationList(organizations: List[Organization]) derives JsonCodec, Schema

/**
 * Where GitHub sends the browser back: after the App's creation, and after its
 * installation.
 */
final case class OrganizationStart(
  owner: String,
  redirectUrl: String,
  setupUrl: Option[String] = None,
  appName: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * What the browser posts to GitHub: `manifest` as the form's one field, to
 * `formUrl`.
 */
final case class OrganizationManifest(formUrl: String, manifest: String, state: String) derives JsonCodec, Schema

/**
 * GitHub's one-time code, and the state it came back with.
 */
final case class OrganizationApp(code: String, state: String) derives JsonCodec, Schema:
  override def toString: String = "OrganizationApp(<hidden>)"

final case class OrganizationApproval(user: UUID) derives JsonCodec, Schema

/**
 * `role` stays text: `owner`, `not_owner`, or `unknown` when GitHub didn't say.
 */
final case class Ownership(owner: String, role: String) derives JsonCodec, Schema

final case class OrganizationInstallation(installationId: String) derives JsonCodec, Schema

/**
 * What an admin makes of a user: the API's `UserUpdate` takes only these.
 */
final case class UserUpdate(state: NewUserState) derives JsonCodec, Schema

enum NewUserState(val word: String):
  case Active    extends NewUserState("active")
  case Suspended extends NewUserState("suspended")

object NewUserState:
  def of(word: String): Either[String, NewUserState] = values.find(_.word == word).toRight(s"state $word")

  given JsonCodec[NewUserState] = JsonCodec.string.transformOrFail(of, _.word)
  given Schema[NewUserState]    = Schema.derivedEnumeration[NewUserState](encode = Some(_.word))

final case class UserAddition(github: String, githubId: Option[Long]) derives JsonCodec, Schema

final case class GitHubAccount(github: String, githubId: Long) derives JsonCodec, Schema

final case class AgentList(agents: List[Agent]) derives JsonCodec, Schema

/**
 * The states stay text, here and below. `harness`, an agent's or a run's, is
 * absent when nothing recorded it as it started.
 */
final case class Agent(
  name: String,
  repository: String,
  state: String,
  detail: Option[String],
  grant: Grant,
  workspace: Workspace,
  harness: Option[String] = None
) derives JsonCodec,
      Schema

final case class Grant(state: String, reason: Option[String], expiresAt: Option[OffsetDateTime])
    derives JsonCodec,
      Schema

final case class Workspace(state: String) derives JsonCodec, Schema

/**
 * `credentials`: provider → choice.
 */
final case class AgentStart(
  repository: String,
  profile: Option[String],
  ttlSeconds: Option[Int],
  credentials: Option[Map[String, String]]
) derives JsonCodec,
      Schema

/**
 * One step of a start, for people.
 */
final case class Progress(message: String) derives JsonCodec

final case class Extension(ttlSeconds: Int) derives JsonCodec, Schema

final case class Expiry(expiresAt: OffsetDateTime) derives JsonCodec, Schema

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
  trigger: Option[RunTrigger] = None,
  harness: Option[String] = None
) derives JsonCodec,
      Schema

final case class RunTrigger(label: String, issue: Int) derives JsonCodec, Schema

final case class ProfileList(default: String, profiles: List[Profile]) derives JsonCodec, Schema

/**
 * `declaredBy` is a handle, absent for a profile from Angband's configuration.
 * `image` and `workspaceSize` are what agents get: the cluster's defaults when
 * it names none, and `clusterDefaults` then names them (absent: an angband-api
 * too old to say). `credentials` are the providers its `harness` uses; both are
 * absent when it is too old.
 */
final case class Profile(
  name: String,
  image: String,
  secrets: List[String],
  repositoryScoped: Option[List[String]],
  hosts: List[String],
  workspaceSize: String,
  env: Option[List[ProfileEnv]],
  triggers: Option[Boolean],
  declaredBy: Option[String],
  clusterDefaults: Option[List[String]] = None,
  harness: Option[String] = None,
  credentials: Option[List[String]] = None
) derives JsonCodec,
      Schema

final case class ProfileEnv(name: String, placeholder: String) derives JsonCodec, Schema

/**
 * What an admin declares: see `PUT /profiles/{profile}`.
 */
final case class ProfileDeclaration(
  image: Option[String],
  secrets: Option[List[String]],
  repositoryScoped: Option[List[String]],
  hosts: List[String],
  env: Option[List[ProfileEnv]],
  workspaceSize: Option[String],
  triggers: Option[Boolean],
  harness: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * What a profile may choose from. `secrets` is absent when angband-api can't
 * read the catalog, and `harnesses` when it is too old to say.
 */
final case class Providers(
  hosts: List[String],
  secrets: Option[List[String]],
  harnesses: Option[List[Harness]] = None
) derives JsonCodec,
      Schema

final case class Harness(name: String, default: Option[Boolean], credentials: List[String]) derives JsonCodec, Schema

final case class CredentialProviderList(providers: List[CredentialProvider]) derives JsonCodec, Schema

final case class CredentialProvider(name: String, default: String, choices: List[CredentialChoice])
    derives JsonCodec,
      Schema

final case class CredentialChoice(name: String, secret: String, hosts: List[String], personal: Option[Boolean] = None)
    derives JsonCodec,
      Schema

/**
 * As we read one: `runAs` stays text, like the states.
 */
final case class RepositoryTrigger(
  label: String,
  command: List[String],
  profile: Option[String] = None,
  runAs: Option[String] = None
) derives JsonCodec,
      Schema

/**
 * As we send one.
 */
final case class NewTrigger(label: String, command: List[String], profile: Option[String], runAs: TriggerRunAs)
    derives JsonCodec,
      Schema

enum TriggerRunAs(val word: String):
  case Labeller            extends TriggerRunAs("labeller")
  case Federated           extends TriggerRunAs("federated")
  case LabellerOrFederated extends TriggerRunAs("labeller-or-federated")

object TriggerRunAs:
  def of(word: String): Either[String, TriggerRunAs] = values.find(_.word == word).toRight(s"runAs $word")

  given JsonCodec[TriggerRunAs] = JsonCodec.string.transformOrFail(of, _.word)
  given Schema[TriggerRunAs]    = Schema.derivedEnumeration[TriggerRunAs](encode = Some(_.word))

final case class RepositoryDeclaration(repository: String, profile: Option[String], triggers: List[NewTrigger])
    derives JsonCodec,
      Schema

final case class RepositoryTriggers(profile: Option[String], triggers: List[NewTrigger]) derives JsonCodec, Schema

/**
 * `declaredBy` is a GitHub handle, or the id of someone who isn't a user any
 * more; absent for a repository from Angband's configuration.
 */
final case class DeclaredRepository(
  repository: String,
  triggers: List[RepositoryTrigger],
  state: String,
  running: List[Int],
  profile: Option[String] = None,
  declaredBy: Option[String] = None,
  detail: Option[String] = None,
  createdAt: Option[OffsetDateTime] = None // the API's, always: we don't read it
) derives JsonCodec,
      Schema

final case class DeclaredRepositoryList(repositories: List[DeclaredRepository]) derives JsonCodec, Schema

object DecisionEvent:
  val decision = "decision"

/**
 * `progress`, then one `done` or `error`.
 */
object StartEvent:
  val progress = "progress"
  val done     = "done"
  val error    = "error"

object ProblemCode:
  val nameTaken = "name_taken"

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
