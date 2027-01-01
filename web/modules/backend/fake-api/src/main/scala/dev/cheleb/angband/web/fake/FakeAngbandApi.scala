package dev.cheleb.angband.web.fake

import dev.cheleb.angband.web.angbandapi.*
import sttp.capabilities.zio.ZioStreams
import sttp.model.sse.ServerSentEvent
import sttp.model.{HeaderNames, StatusCode}
import sttp.tapir.*
import sttp.tapir.server.ServerEndpoint
import sttp.tapir.server.ziohttp.ZioHttpInterpreter
import sttp.tapir.ztapir.ZioServerSentEvents
import zio.*
import zio.http.{Handler, Method, Request, Response, Routes, Server, WebSocketChannel, WebSocketConfig, WebSocketFrame}
import zio.http.ChannelEvent
import zio.http.ChannelEvent.Read
import zio.http.handler
import zio.http.string
import zio.json.*
import zio.stream.ZStream

import java.nio.charset.StandardCharsets.UTF_8
import java.time.OffsetDateTime
import java.util.UUID

/**
 * A stand-in for angband-api and for GitHub's page, for the tests and for
 * working on the pages. It serves `AngbandApi`'s own endpoints, so it answers
 * what the contract says. Nothing here is secret, or real.
 */
final class FakeAngbandApi private (
  self: UIO[String],
  callback: String,
  state: Ref.Synchronized[FakeAngbandApi.State],
  live: Hub[FakeAngbandApi.Happened]
):

  import FakeAngbandApi.*

  /**
   * What GitHub's page does when `who` says yes: where it sends the browser.
   */
  def approve(who: Account, loginState: String, challenge: String): UIO[String] =
    for
      code <- Pkce.random
      _    <- state.update(s => s.copy(codes = s.codes.updated(code, (who, challenge))))
    yield s"$callback?code=$code&state=$loginState"

  /**
   * Back to a scenario (`None`: the last one chosen), as `POST /fake/reset`
   * does. What was changed is forgotten, but the sessions stay: no one is
   * signed out, though whoever the scenario doesn't know is then refused.
   */
  def reset(to: Option[Scenario]): UIO[Scenario] =
    for
      chosen <- state.modify { s =>
                  val next = to.getOrElse(s.scenario)
                  val kept = State(
                    Nil,
                    tokens = s.tokens,
                    codes = s.codes,
                    followers = s.followers,
                    cuts = s.cuts,
                    held = s.held,
                    pace = s.pace,
                    scenario = next
                  )
                  (next, kept)
                }
      now <- Clock.currentDateTime
      _   <- chosen.seed(this, now)
    yield chosen

  /**
   * For a scenario's data.
   */
  private[fake] def change(f: State => State): UIO[Unit] = state.update(f)

  def setState(id: UUID, to: String): UIO[Unit] =
    state.update(s => s.copy(users = s.users.map(u => if u.id == id then u.copy(state = to) else u)))

  def remove(githubId: Long): UIO[Unit]           = state.update(s => s.copy(users = s.users.filterNot(_.githubId == githubId)))
  def add(who: Account): UIO[Unit]                = state.update(s => s.copy(users = s.users :+ userOf(who, UserState.active)))
  def users: UIO[List[User]]                      = state.get.map(_.users)
  def agents(of: Account, are: Agent*): UIO[Unit] =
    state.update(s => s.copy(agents = s.agents.updated(idOf(of.githubId), are.toList)))

  /**
   * The gateway decides on a request of their agent.
   */
  def decide(whose: Account, agent: String, decision: Decision): UIO[Unit] =
    val happened = Happened(idOf(whose.githubId), agent, decision)
    state.update(s => s.copy(decisions = s.decisions :+ happened)) *> live.publish(happened).unit

  /**
   * The agents being started wait there, or go on.
   */
  def holdStarts(is: Boolean): UIO[Unit] = state.update(_.copy(held = is))

  /**
   * Between two steps of a start.
   */
  def pace(is: Duration): UIO[Unit] = state.update(_.copy(pace = is))

  /**
   * The workspaces kept when their agent was stopped.
   */
  def keptWorkspaces: UIO[Set[String]] = state.get.map(_.kept)

  def runs(of: Account, are: Run*): UIO[Unit] =
    state.update(s => s.copy(runs = s.runs.updated(idOf(of.githubId), are.toList)))

  /**
   * Those a label starts for the organization.
   */
  def organizationRuns(are: Run*): UIO[Unit] = state.update(_.copy(organizationRuns = are.toList))

  /**
   * Their run's command writes this. Runs' names are unique here.
   */
  def write(run: String, text: String): UIO[Unit] =
    state.update(s => s.copy(outputs = s.outputs.updatedWith(run)(past => Some(past.getOrElse(Vector.empty) :+ text))))

  /**
   * Their run is over, or not any more.
   */
  def setRun(run: String, to: String, exitCode: Option[Int] = None): UIO[Unit] =
    state.update(s =>
      s.copy(runs =
        s.runs.map((id, all) =>
          id -> all.map(r => if r.name == run then r.copy(state = to, exitCode = exitCode) else r)
        )
      )
    )

  /**
   * angband-api loses what it was sending, as when it restarts.
   */
  def cutOutputs: UIO[Unit] = state.update(s => s.copy(cuts = s.cuts + 1))

  /**
   * How many are following an agent, or a run's output, now.
   */
  def followers: UIO[Int] = state.get.map(_.followers)

  def down(is: Boolean): UIO[Unit] = state.update(_.copy(down = is))

  /**
   * As if declared without the web UI. `of` None: from Angband's configuration.
   */
  def declare(of: Option[Account], repository: String, triggers: RepositoryTrigger*): UIO[Unit] =
    state.update(
      _.declaring(
        DeclaredRepository(repository, triggers.toList, "watched", Nil, None, of.map(_.github), createdAt = Some(since))
      )
    )

  def repositories: UIO[List[DeclaredRepository]] = state.get.map(_.repositories)

  /**
   * The issues whose run is going on this repository.
   */
  def running(repository: String, issues: Int*): UIO[Unit] =
    state.update(s =>
      s.copy(repositories =
        s.repositories.map(r => if r.repository == repository then r.copy(running = issues.toList) else r)
      )
    )

  private val startWebLogin = AngbandApi.startWebLogin.serverLogic[Task](request =>
    self.flatMap(url =>
      answer(_ =>
        Right(WebLogin(s"$url/login/oauth/authorize?state=${request.state}&code_challenge=${request.codeChallenge}"))
      )
    )
  )

  private val finishWebLogin = AngbandApi.finishWebLogin.serverLogic[Task](request =>
    state
      .modify { s =>
        val used   = s.copy(codes = s.codes - request.code)
        val result = s.codes.get(request.code) match
          case Some((who, challenge)) if Pkce.challenge(request.codeVerifier) == challenge =>
            s.users.find(_.githubId == who.githubId) match
              case None =>
                Left(
                  problem(403, "not_a_user", "not a user").copy(account = Some(GitHubAccount(who.github, who.githubId)))
                )
              case Some(user) if user.state == UserState.suspended =>
                Left(problem(403, "user_suspended", "an admin has suspended you"))
              case Some(user) => Right(user)
          case _ => Left(problem(400, "login_expired", "this login is over, or was used already: start again"))
        (result, used)
      }
      .flatMap {
        case Left(refused) => ZIO.succeed(Left(refused))
        case Right(user)   =>
          for
            now   <- Clock.currentDateTime
            token <- Pkce.random
            _     <- state.update(s => s.copy(tokens = s.tokens.updated(token, user.id)))
            s     <- state.get
          yield Right(Token(token, now.plusHours(12), meOf(user, s)))
      }
  )

  private val me = AngbandApi.me
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user => _ => state.get.map(meOf(user, _)))

  private val putPreferences = AngbandApi.putPreferences
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      wanted =>
        state.modify { s =>
          val offered = providers.providers.map(p => p.name -> p.choices.map(_.name)).toMap
          wanted.credentials.find((p, c) => !offered.get(p).exists(_.contains(c))) match
            case Some((p, c)) => (Left(problem(400, "invalid", s"$p has no credential $c")), s)
            case None         => (Right(wanted), s.copy(preferences = s.preferences.updated(user.id, wanted.credentials)))
        }
    )

  private val personalSecrets = AngbandApi.personalSecrets
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user => _ => state.get.map(s => PersonalSecretList(personal.map(s.personalSecretOf(user, _)))))

  private val putSecret = AngbandApi.putSecret
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (name, secret) =>
        Clock.currentDateTime.flatMap(now =>
          state.modify(s =>
            if !personal.contains(name) then (Left(problem(404, "not_found", s"no personal secret $name")), s)
            else
              val stored = s.copy(secrets = s.secrets.updated((user.id, name), (secret.value, now)))
              (Right(stored.personalSecretOf(user, name)), stored)
          )
        )
    )

  private val deleteSecret = AngbandApi.deleteSecret
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      name =>
        state.modify(s =>
          if !personal.contains(name) then (Left(problem(404, "not_found", s"no personal secret $name")), s)
          else (Right(()), s.copy(secrets = s.secrets - ((user.id, name))))
        )
    )

  private val listUsers = AngbandApi.users
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => UserList(s.users)))

  private val addUser = AngbandApi.addUser
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ =>
      addition =>
        state.modify { s =>
          accounts.find(_.github == addition.github) match
            case None                                                 => (Left(problem(404, "not_found", s"GitHub has no ${addition.github}")), s)
            case Some(a) if addition.githubId.exists(_ != a.githubId) =>
              (Left(problem(409, "conflict", s"${addition.github} is someone else's now")), s)
            case Some(a) =>
              s.users.find(_.githubId == a.githubId) match
                case Some(user) if user.state == UserState.active => (Right(user), s)
                case Some(user)                                   => (Left(problem(409, "conflict", s"${a.github} is ${user.state}")), s)
                case None                                         =>
                  val user = User(idOf(a.githubId), a.github, a.githubId, UserState.active, createdAt = Some(since))
                  (Right(user), s.copy(users = s.users :+ user))
        }
    )

  private val updateUser = AngbandApi.updateUser
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(admin =>
      (id, wanted) =>
        state.modify(s =>
          s.users.find(_.id == id) match
            case None                      => (Left(problem(404, "not_found", s"no user $id")), s)
            case Some(_) if id == admin.id =>
              (Left(problem(409, "conflict", "an admin can't change their own state")), s)
            case Some(user) =>
              val changed = user.copy(state = wanted.state.word)
              (Right(changed), s.copy(users = s.users.map(u => if u.id == id then changed else u)))
        )
    )

  /**
   * As angband-api: an admin's, any user but a pending one, themselves
   * included; the owner lower-cased; neither takes it back.
   */
  private val setUserFederated = AngbandApi.setUserFederated
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ =>
      (id, owner, wanted) =>
        state.modify(s =>
          s.users.find(_.id == id) match
            case None                                          => (Left(problem(404, "not_found", s"no user $id")), s)
            case Some(user) if user.state == UserState.pending =>
              (Left(problem(409, "conflict", s"${user.github} is pending: approve them first")), s)
            case Some(user) if (wanted.agents || wanted.runs) && !user.organizations.contains(owner.toLowerCase) =>
              (Left(problem(409, "conflict", s"${user.github} isn't granted $owner: grant it first")), s)
            case Some(user) =>
              val o      = owner.toLowerCase
              val others = user.federated.filterNot(_.owner == o)
              val now    =
                if wanted.agents || wanted.runs then others :+ FederatedGrant(o, wanted.agents, wanted.runs) else others
              val changed = user.copy(federated = now.sortBy(_.owner))
              (Right(changed), s.copy(users = s.users.map(u => if u.id == id then changed else u)))
        )
    )

  /**
   * As angband-api: an admin's, on an organization Angband knows; taken back,
   * the Claude and Gemini access there goes with it.
   */
  private def organizationOf(id: java.util.UUID, owner: String, grant: Boolean) = state.modify { s =>
    val o = owner.toLowerCase
    s.users.find(_.id == id) match
      case None                                                   => (Left(problem(404, "not_found", s"no user $id")), s)
      case Some(user) if grant && user.state == UserState.pending =>
        (Left(problem(409, "conflict", s"${user.github} is pending: approve them first")), s)
      case Some(_) if grant && !s.organizations.exists(_.owner.equalsIgnoreCase(o)) =>
        (Left(problem(409, "conflict", s"Angband isn't installed on $owner")), s)
      case Some(user) =>
        val others  = user.organizations.filterNot(_ == o)
        val changed =
          if grant then user.copy(organizations = (o :: others).sorted)
          else user.copy(organizations = others, federated = user.federated.filterNot(_.owner == o))
        (Right(changed), s.copy(users = s.users.map(u => if u.id == id then changed else u)))
  }

  private val grantUserOrganization = AngbandApi.grantUserOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => (id, owner) => organizationOf(id, owner, grant = true))

  private val revokeUserOrganization = AngbandApi.revokeUserOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => (id, owner) => organizationOf(id, owner, grant = false))

  private val agents = AngbandApi.agents
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user => _ => state.get.map(s => AgentList(s.agentsOf(user))))

  private val agent = AngbandApi.agent
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => name => state.get.map(_.agentOf(user, name)))

  private val followStart = AngbandApi.followStart
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user =>
      (name, wanted) => ZIO.succeed(ZioServerSentEvents.serialiseSSEToBytes(steps(user, name, wanted)))
    )

  /**
   * As angband-api's: what it refuses comes as an event too, and leaving the
   * stream stops the start.
   */
  private def steps(user: User, name: String, wanted: AgentStart): ZStream[Any, Nothing, ServerSentEvent] =
    val say                              = (step: String) => ServerSentEvent(Some(Progress(step).toJson), Some(StartEvent.progress))
    def change(f: Agent => Agent)        = state.update(_.changing(user, name)(f))
    def next(does: UIO[ServerSentEvent]) =
      ZStream.fromZIO(
        state.get
          .map(_.pace)
          .flatMap(ZIO.sleep(_)) *> state.get.map(_.held).delay(10.millis).repeatWhile(identity) *> does
      )
    val goesOn = ZStream.unwrapScoped(
      for
        _    <- ZIO.acquireRelease(state.update(_.following(1)))(_ => state.update(_.following(-1)))
        now  <- Clock.currentDateTime
        until = now.plusSeconds(wanted.ttlSeconds.getOrElse(28800).toLong)
        _    <- state.update(s =>
               if s.agentOf(user, name).isRight then s
               else
                 s.copy(agents =
                   s.agents.updated(
                     user.id,
                     s.agentsOf(user) :+ agentOf(name, wanted.repository, "starting", harness = s.harnessOf(wanted))
                   )
                 )
             )
      yield ZStream.succeed(say(s"grant $name: until $until")) ++
        next(
          change(_.copy(grant = Grant("accepted", None, Some(until))))
            .as(say(s"agent $name: created (pod agent-$name-0)"))
        ) ++
        next(ZIO.succeed(say(s"agent $name: image follows contract version 2"))) ++
        next(ZIO.succeed(say(s"agent $name up: ${wanted.repository} at 1a2b3c4 A first commit"))) ++
        next(
          change(_.copy(state = "ready")) *> state.get.map(s =>
            s.agentOf(user, name).fold(stopped, up => ServerSentEvent(Some(up.toJson), Some(StartEvent.done)))
          )
        )
    )
    ZStream.fromZIO(state.get).flatMap { s =>
      if s.agentOf(user, name).exists(_.repository != wanted.repository) then
        ZStream.succeed(stopped(problem(409, "name_taken", s"agent $name already exists, for another")))
      else if s.foreign(wanted).nonEmpty then
        ZStream.succeed(
          stopped(
            problem(400, "invalid", s"credential ${s.foreign(wanted).mkString}: the profile's harness doesn't use it")
          )
        )
      else
        s.mayStart(user, wanted.repository, wanted.profile)
          .fold(
            refused => ZStream.succeed(stopped(refused)),
            // One that angband-authz refuses, once it's begun.
            full =>
              if full == "angband/refused" then
                ZStream(say(s"grant $name"), stopped(problem(409, "conflict", s"grant $name not accepted")))
              else goesOn
          )
    }

  private def stopped(why: Problem) = ServerSentEvent(Some(why.toJson), Some(StartEvent.error))

  private val extendAgent = AngbandApi.extendAgent
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (name, extension) =>
        for
          now <- Clock.currentDateTime
          at   = now.plusSeconds(extension.ttlSeconds.toLong)
          is  <-
            state.modify(s =>
              (s.agentOf(user, name), s.changing(user, name)(a => a.copy(grant = a.grant.copy(expiresAt = Some(at)))))
            )
        yield is.map(_ => Expiry(at))
    )

  private val stopAgent = AngbandApi.stopAgent
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (name, keep) =>
        state.modify(s =>
          (
            s.agentOf(user, name).map(_ => ()),
            s.copy(
              agents = s.agents.updated(user.id, s.agentsOf(user).filterNot(_.name == name)),
              kept = if keep && s.agentOf(user, name).isRight then s.kept + name else s.kept - name
            )
          )
        )
    )

  private val followDecisions = AngbandApi.followDecisions
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (name, since, _) =>
        state.get
          .map(_.agentOf(user, name))
          .map(_.map(_ => ZioServerSentEvents.serialiseSSEToBytes(follow(user, name, since))))
    )

  private def follow(user: User, agent: String, since: Option[OffsetDateTime]) =
    val one = (d: Decision) => ServerSentEvent(data = Some(d.toJson), eventType = Some(DecisionEvent.decision))
    ZStream.unwrapScoped(
      for
        queue <- live.subscribe
        _     <- ZIO.acquireRelease(state.update(_.following(1)))(_ => state.update(_.following(-1)))
        now   <- Clock.currentDateTime
        from   = since.getOrElse(now.minusMinutes(10))
        past  <- state.get.map(_.decisions)
      yield (ZStream.fromIterable(past) ++ ZStream.fromQueue(queue))
        .filter(h => h.user == user.id && h.agent == agent && !h.decision.time.isBefore(from))
        .map(h => one(h.decision))
        .merge(ZStream.succeed(ServerSentEvent(eventType = Some("ping"))).repeat(Schedule.spaced(1.second)))
    )

  private val runs = AngbandApi.runs
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => owner => state.get.map(_.runsOf(user, owner).map(RunList(_))))

  private val run = AngbandApi.run
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => (name, owner) => state.get.map(_.runOf(user, owner, name)))

  private val stopRun = AngbandApi.stopRun
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      name =>
        state.modify(s =>
          (
            s.runOf(user, RunOwner.Me, name).map(_ => ()),
            s.copy(runs = s.runs.updated(user.id, s.runs.getOrElse(user.id, Nil).filterNot(_.name == name)))
          )
        )
    )

  /**
   * As angband-api: no answer before the first byte, or the end.
   */
  private val followOutput = AngbandApi.followOutput
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (name, owner, _) =>
        state.get.flatMap { s =>
          s.runOf(user, owner, name) match
            case Left(refused)                       => ZIO.succeed(Left(refused))
            case Right(r) if r.reason.contains(gone) =>
              ZIO.succeed(Left(problem(504, "timeout", s"run $name has no pod")))
            case Right(_) =>
              next(name, 0, s.cuts).as(Right(written(name, s.cuts).via(zio.stream.ZPipeline.utf8Encode)))
        }
    )

  private def written(run: String, cuts: Int): ZStream[Any, Nothing, String] =
    ZStream
      .acquireReleaseWith(state.update(_.following(1)))(_ => state.update(_.following(-1)))
      .flatMap(_ => ZStream.unfoldZIO(0)(seen => next(run, seen, cuts).map(_.map(_ -> (seen + 1)))))

  private def next(run: String, seen: Int, cuts: Int): UIO[Option[String]] =
    state.get.flatMap { s =>
      s.outputs.getOrElse(run, Vector.empty).lift(seen) match
        case Some(text)                              => ZIO.some(text)
        case None if s.isOver(run) || s.cuts != cuts => ZIO.none
        case None                                    => next(run, seen, cuts).delay(20.millis)
    }

  private val profiles = AngbandApi.profiles
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => ProfileList("repo-rw", s.profiles.sortBy(_.name))))

  private val declareProfile = AngbandApi.declareProfile
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(admin => (name, d) => state.modify(_.declareProfile(admin, name, d)))

  private val removeProfile = AngbandApi.removeProfile
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => name => state.modify(_.removeProfile(name)))

  private val listProviders = AngbandApi.providers
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(_ => _ => ZIO.succeed(Providers(providerHosts, Some(catalog), Some(harnesses))))

  private val credentials = AngbandApi.credentials
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(_ => _ => ZIO.succeed(providers))

  private val listRepositories = AngbandApi.repositories
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => DeclaredRepositoryList(s.repositories)))

  private val declareRepository = AngbandApi.declareRepository
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => d => state.modify(_.declare(user, d.repository, RepositoryTriggers(d.profile, d.triggers))))

  private val updateRepository = AngbandApi.updateRepository
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => (owner, repo, wanted) => state.modify(_.change(user, s"$owner/$repo", wanted)))

  private val removeRepository = AngbandApi.removeRepository
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => (owner, repo) => state.modify(_.remove(user, s"$owner/$repo")))

  private val owners = AngbandApi.owners
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user =>
      _ =>
        state.get.map(s =>
          OwnerList(
            s.organizations
              .filter(o => o.state == "ready" && user.organizations.contains(o.owner.toLowerCase))
              .map(_.owner)
              .sortBy(_.toLowerCase),
            others = false
          )
        )
    )

  private val ownerRepositories = AngbandApi.ownerRepositories
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      owner =>
        state.get.map(
          _.mayWorkIn(user, owner)
            .map(_ => OwnerRepositoryList(reached.getOrElse(owner.toLowerCase, Nil).sortBy(_.toLowerCase)))
        )
    )

  private val repositoryAccess = AngbandApi.repositoryAccess
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (owner, repo, use, profile) =>
        state.get.map(s =>
          (use match
            case RepositoryUse.Agent       => s.mayStart(user, s"$owner/$repo", profile)
            case RepositoryUse.Declaration => s.mayDeclare(user, s"$owner/$repo")
          ).map(RepositoryAccess(_))
        )
    )

  /**
   * Organizations (step 14e), as angband-api: an admin's; the catalog's and one
   * made by hand aren't the API's to change. GitHub's code for `owner` is
   * `c-<owner>`, once; installing gives 4711. Someone an admin accepted to
   * onboard one (plans/organization-requests.md) makes its App and installs it,
   * once each.
   */
  private val listOrganizations = AngbandApi.organizations
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => OrganizationList(s.organizations)))

  private val startOrganization = AngbandApi.startOrganization
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => start => self.flatMap(url => state.modify(_.startOrganization(user, url, start))))

  private val finishOrganizationApp = AngbandApi.finishOrganizationApp
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => (owner, app) => self.flatMap(url => state.modify(_.finishOrganization(user, url, owner, app))))

  private val setOrganizationInstallation = AngbandApi.setOrganizationInstallation
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user => (owner, in) => state.modify(_.installOrganization(user, owner, in.installationId)))

  private val removeOrganization = AngbandApi.removeOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => owner => state.modify(_.removeOrganization(owner)))

  private val deleteOrganizationKey = AngbandApi.deleteOrganizationKey
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => owner => state.modify(_.deleteKey(owner)))

  private val onboardings = AngbandApi.onboardings
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(user =>
      _ =>
        state.get.map(s =>
          OrganizationList(
            s.organizations.filter(_.onboarder.contains(user.id)).map(_.copy(anthropic = None, google = None))
          )
        )
    )

  private val approveOrganization = AngbandApi.approveOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ =>
      (owner, approval) =>
        Clock.currentDateTime
          .flatMap(now => state.modify(_.approveOrganization(owner, approval.user, now.plusHours(1))))
    )

  /**
   * Too late to make its App.
   */
  def expire(owner: String): UIO[Unit] =
    state.update(s =>
      s.copy(organizations =
        s.organizations.map(o =>
          if o.owner.equalsIgnoreCase(owner) && o.state == "approved" then
            o.copy(state = "expired", expiresAt = Some(since))
          else o
        )
      )
    )

  /**
   * GitHub's page again. Who they say they are there must be who they are here;
   * the organization's name says their role: `closed` in it, GitHub can't say;
   * `theirs`, they aren't an owner; any other, they are.
   */
  private val startOwnershipCheck = AngbandApi.startOwnershipCheck
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(_ =>
      (owner, request) =>
        self.flatMap(url =>
          answer(s =>
            Either.cond(
              !s.organizations.exists(_.owner.equalsIgnoreCase(owner)),
              WebLogin(
                s"$url/login/oauth/authorize?state=${request.state}&code_challenge=${request.codeChallenge}&scope=read:org"
              ),
              problem(409, "conflict", s"$owner is in Angband already, or being onboarded: ask an admin")
            )
          )
        )
    )

  private val finishOwnershipCheck = AngbandApi.finishOwnershipCheck
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogic(user =>
      (owner, request) =>
        state.modify { s =>
          val result = s.codes.get(request.code) match
            case Some((who, challenge)) if Pkce.challenge(request.codeVerifier) == challenge =>
              if s.organizations.exists(_.owner.equalsIgnoreCase(owner)) then
                Left(problem(409, "conflict", s"$owner is in Angband already, or being onboarded: ask an admin"))
              else if who.githubId != user.githubId then
                Left(problem(403, "forbidden", s"GitHub answered for ${who.github}, and you're ${user.github} here"))
              else
                val name = owner.toLowerCase
                Right(
                  Ownership(
                    owner,
                    if name.contains("closed") then "unknown"
                    else if name.contains("theirs") then "not_owner"
                    else "owner"
                  )
                )
            case _ => Left(problem(400, "login_expired", "this login is over, or was used already: start again"))
          (result, s.copy(codes = s.codes - request.code))
        }
    )

  /**
   * Anthropic organizations (step 16c): acme is ready, other refused; the
   * catalog's own organization can't be linked. Step 17e: an admin adds one,
   * checking at first and ready once listed (as angband-authz's check would
   * be), unless its federation rule is fdrl_refused…; removes one added here,
   * unlinked.
   */
  private val anthropicOrganizations = AngbandApi.anthropicOrganizations
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => AnthropicOrganizationList(s.anthropicListed)))

  private val addAnthropicOrganization = AngbandApi.addAnthropicOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => add => state.modify(_.addAnthropic(add)))

  private val removeAnthropicOrganization = AngbandApi.removeAnthropicOrganization
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => name => state.modify(_.removeAnthropic(name)))

  private val setOrganizationAnthropic = AngbandApi.setOrganizationAnthropic
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => (owner, choice) => state.modify(_.linkOrganization(owner, choice.name)))

  /**
   * Google Cloud projects (step 18e): the same, with gemini-dev and gemini-old;
   * refused when its provider is `refused`.
   */
  private val googleCloudProjects = AngbandApi.googleCloudProjects
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogicSuccess(_ => _ => state.get.map(s => GoogleCloudProjectList(s.googleListed)))

  private val addGoogleCloudProject = AngbandApi.addGoogleCloudProject
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => add => state.modify(_.addGoogle(add)))

  private val removeGoogleCloudProject = AngbandApi.removeGoogleCloudProject
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => name => state.modify(_.removeGoogle(name)))

  private val setOrganizationGoogle = AngbandApi.setOrganizationGoogle
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => (owner, choice) => state.modify(_.linkGoogle(owner, choice.name)))

  /**
   * The images agents may run (plans/agent-image-list.md). What an inspection
   * finds is in the name: one with `antigravity` has that harness, one with
   * `both` has both, one with `broken` is refused, and any other has claude.
   * The answer says `inspecting`, the list what was found.
   */
  private val agentImages = AngbandApi.agentImages
    .serverSecurityLogic[User, Task](token => answer(_.who(token)))
    .serverLogicSuccess(_ => _ => state.get.map(_.imageList))

  private val addAgentImage = AngbandApi.addAgentImage
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => add => state.modify(_.addImage(add.image)))

  private val inspectAgentImage = AngbandApi.inspectAgentImage
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => name => state.modify(_.inspectImage(name)))

  private val removeAgentImage = AngbandApi.removeAgentImage
    .serverSecurityLogic[User, Task](token => answer(_.admin(token)))
    .serverLogic(_ => name => state.modify(_.removeImage(name)))

  /**
   * GitHub's page that makes an App from a manifest: its button sends the
   * browser back to the manifest's `redirect_url`, with the code and the state.
   * A page, as GitHub's, not a redirect: the policy of the page that posts here
   * would block that.
   */
  private val manifestForm = endpoint.post
    .in("organizations" / path[String]("owner") / "settings" / "apps" / "new")
    .in(query[String]("state"))
    .in(formBody[Map[String, String]])
    .out(htmlBodyUtf8)
    .errorOut(stringBody)
    .serverLogic[Task]((owner, onboarding, form) =>
      ZIO.succeed(
        form
          .get("manifest")
          .flatMap(_.fromJson[zio.json.ast.Json.Obj].toOption)
          .flatMap(_.get("redirect_url").flatMap(_.asString))
          .map(back => s"$back${if back.contains('?') then '&' else '?'}code=c-$owner&state=$onboarding")
          .map(_.replace("&", "&amp;").replace("\"", "&quot;").replace("<", "&lt;"))
          .map(to =>
            s"""<!DOCTYPE html><title>Not GitHub</title><h1>Not GitHub: a new App</h1><p><a href="$to">Create it</a>"""
          )
          .toRight("Invalid GitHub App configuration")
      )
    )

  /**
   * GitHub's page that installs an App: back to its setup URL.
   */
  private val installPage = endpoint.get
    .in("apps" / path[String]("slug") / "installations" / "new")
    .out(statusCode(StatusCode.Found))
    .out(header[String](HeaderNames.Location))
    .errorOut(stringBody)
    .serverLogic[Task](slug =>
      state.get.map(
        _.setupUrls
          .get(slug)
          .map(setup => s"$setup${if setup.contains('?') then '&' else '?'}installation_id=4711&setup_action=install")
          .toRight("Not Found")
      )
    )

  private def answer[A](f: State => Either[Problem, A]): UIO[Either[Problem, A]] =
    state.get.map(s => if s.down then Left(problem(503, "unavailable", "try again")) else f(s))

  /**
   * Not angband-api's: `POST /fake/reset?scenario=busy` brings a scenario back
   * without a restart.
   */
  private val resetEndpoint = endpoint.post
    .in("fake" / "reset")
    .in(query[Option[String]]("scenario"))
    .out(stringBody)
    .errorOut(statusCode(StatusCode.BadRequest).and(stringBody))
    .serverLogic[Task](name =>
      ZIO
        .foreach(name)(n => ZIO.fromEither(Scenario.named(n)))
        .either
        .flatMap {
          case Left(wrong) => ZIO.succeed(Left(wrong))
          case Right(to)   => reset(to).map(chosen => Right(s"${chosen.name}\n"))
        }
    )

  /**
   * GitHub's page: choose who you are.
   */
  private val page = endpoint.get
    .in("login" / "oauth" / "authorize")
    .in(query[String]("state"))
    .in(query[String]("code_challenge"))
    .out(htmlBodyUtf8)
    .serverLogicSuccess[Task]((loginState, challenge) =>
      ZIO.succeed(
        accounts
          .map(a =>
            s"""<p><a href="/as/${a.github}?state=$loginState&code_challenge=$challenge">${a.github}: ${a.what}</a>"""
          )
          .mkString(
            "<!DOCTYPE html><title>Not GitHub</title><h1>Not GitHub: who are you?</h1>",
            "\n",
            s"""<p><a href="$callback?error=access_denied&state=$loginState">Refuse</a>"""
          )
      )
    )

  private val choose = endpoint.get
    .in("as" / path[String]("who"))
    .in(query[String]("state"))
    .in(query[String]("code_challenge"))
    .out(statusCode(StatusCode.Found))
    .out(header[String](HeaderNames.Location))
    .errorOut(stringBody)
    .serverLogic[Task]((who, loginState, challenge) =>
      accounts.find(_.github == who) match
        case None    => ZIO.succeed(Left("who?"))
        case Some(a) => approve(a, loginState, challenge).map(Right(_))
    )

  /**
   * The frames `flood` has sent: as many as were read, and a few buffers more.
   */
  def flooded: UIO[Long] = state.get.map(_.flooded)

  /**
   * The value angband-api has: a test reads it here, and nowhere else.
   */
  def secretOf(who: Account, name: String): UIO[Option[String]] =
    state.get.map(_.secrets.get((idOf(who.githubId), name)).map(_._1))

  /**
   * `exec` (api/exec.md), with a pretend shell: it echoes what it's sent; a
   * line `size` says the terminal's size, `exit N` ends with N, and anything
   * else is said back. `flood` writes as fast as it's read.
   */
  private val exec: Routes[Any, Response] =
    Routes(
      Method.GET / "v1" / "agents" / string("agent") / "exec" ->
        handler((name: String, request: Request) => opening(name, request))
    )

  private def opening(name: String, request: Request): ZIO[Any, Response, Response] =
    val token             = request.rawHeader("authorization").map(_.stripPrefix("Bearer "))
    val query             = request.queryParameters
    val harness           = query.getAll("harness").headOption.contains("true")
    val offered           = request.rawHeader("sec-websocket-protocol").exists(_.split(',').map(_.trim).contains(Exec.protocol))
    def size(key: String) = query.getAll(key).headOption.flatMap(_.toIntOption).getOrElse(80)
    for
      s     <- state.get
      agent <- ZIO
                 .fromEither(
                   token
                     .toRight(problem(401, "unauthenticated", "log in"))
                     .flatMap(s.who)
                     .flatMap(s.agentOf(_, name))
                     .filterOrElse(
                       a => !harness || a.harness.isDefined,
                       problem(409, "conflict", s"agent $name has no harness")
                     )
                 )
                 .mapError(p => Response.text(p.toJson).status(zio.http.Status.fromInt(p.status)))
      _      <- ZIO.fail(Response.badRequest(s"not ${Exec.protocol}")).unless(offered)
      sizeOf <- Ref.make((size("cols"), size("rows")))
      answer <- Handler
                  .webSocket(ch =>
                    if query.getAll("command").headOption.contains("flood") then flood(ch)
                    else shell(ch, sizeOf, agent.harness.filter(_ => harness))
                  )
                  .withConfig(WebSocketConfig.default.subProtocol(Some(Exec.protocol)))
                  .toResponse
    yield answer

  private def flood(ch: WebSocketChannel): Task[Unit] =
    val frame = Exec.Channel.stdout +: Chunk.fill(65535)('x'.toByte)
    (ch.send(Read(WebSocketFrame.Binary(frame))) *> state.update(s => s.copy(flooded = s.flooded + 1))).forever

  private def shell(ch: WebSocketChannel, sizeOf: Ref[(Int, Int)], harness: Option[String]): Task[Unit] =
    def bytes(channel: Byte, text: String) = Read(
      WebSocketFrame.Binary(channel +: Chunk.fromArray(text.getBytes(UTF_8)))
    )
    def say(text: String) = ch.send(bytes(Exec.Channel.stdout, text))
    def exit(code: Int)   =
      ch.send(bytes(Exec.Channel.exit, s"""{"code":$code}""")) *> ch.send(Read(WebSocketFrame.Close(1000, None)))
    def run(line: String) =
      line.trim match
        case "size"                                 => sizeOf.get.flatMap((c, r) => say(s"size ${c}x$r\r\n"))
        case exiting if exiting.startsWith("exit ") => exit(exiting.stripPrefix("exit ").trim.toIntOption.getOrElse(1))
        case other                                  => say(s"you said: $other\r\n")
    Ref.make("").flatMap { pending =>
      ch.receiveAll {
        case ChannelEvent.UserEventTriggered(ChannelEvent.UserEvent.HandshakeComplete) =>
          ZIO.foreachDiscard(harness)(h => say(s"this is $h\r\n"))
        case Read(WebSocketFrame.Binary(frame)) if frame.headOption.contains(Exec.Channel.resize) =>
          ZIO.foreachDiscard(String(frame.drop(1).toArray, UTF_8).fromJson[Size].toOption)(s =>
            sizeOf.set((s.cols, s.rows))
          )
        case Read(WebSocketFrame.Binary(frame)) if frame.headOption.contains(Exec.Channel.stdin) =>
          val text = String(frame.drop(1).toArray, UTF_8)
          say(text) *> pending
            .modify { before =>
              val all   = before + text
              val lines = all.split("[\r\n]", -1).toList
              (lines.init.filter(_.nonEmpty), lines.last)
            }
            .flatMap(ZIO.foreachDiscard(_)(run))
        case Read(WebSocketFrame.Binary(frame)) if frame.headOption.contains(Exec.Channel.closeStdin) => exit(0)
        case _                                                                                        => ZIO.unit
      }
    }

  private val info = AngbandApi.info.serverLogicSuccess[Task](_ =>
    ZIO.succeed(Info("fake", Map("angband" -> "0.0.0"), List("github-web")))
  )

  /**
   * angband-api's endpoints, as `AngbandApi` has them: under /v1 here.
   */
  private lazy val apiEndpoints =
    List[ServerEndpoint[ZioStreams, Task]](
      info,
      startWebLogin,
      finishWebLogin,
      me,
      putPreferences,
      personalSecrets,
      putSecret,
      deleteSecret,
      listUsers,
      addUser,
      updateUser,
      setUserFederated,
      grantUserOrganization,
      revokeUserOrganization,
      agents,
      agent,
      followStart,
      extendAgent,
      stopAgent,
      followDecisions,
      runs,
      run,
      stopRun,
      followOutput,
      profiles,
      declareProfile,
      removeProfile,
      listProviders,
      credentials,
      listRepositories,
      declareRepository,
      updateRepository,
      removeRepository,
      owners,
      ownerRepositories,
      repositoryAccess,
      listOrganizations,
      startOrganization,
      finishOrganizationApp,
      setOrganizationInstallation,
      removeOrganization,
      deleteOrganizationKey,
      onboardings,
      approveOrganization,
      startOwnershipCheck,
      finishOwnershipCheck,
      anthropicOrganizations,
      setOrganizationAnthropic,
      addAnthropicOrganization,
      removeAnthropicOrganization,
      googleCloudProjects,
      setOrganizationGoogle,
      addGoogleCloudProject,
      removeGoogleCloudProject,
      agentImages,
      addAgentImage,
      inspectAgentImage,
      removeAgentImage
    )

  /**
   * The endpoints of `AngbandApi` it answers: `exec`, a WebSocket, by hand.
   * FakeContractSpec checks that none of ours is missing.
   */
  def served: List[AnyEndpoint] = AngbandApi.exec :: apiEndpoints.map(_.endpoint)

  /**
   * Every answer under /v1 is checked against angband-api's contract
   * (`ContractCheck`).
   */
  private def routes: Routes[Any, Response] =
    ContractCheck.around(
      exec ++ ZioHttpInterpreter().toHttp(
        apiEndpoints.map(_.prependSecurityIn("v1")) ++ List[ServerEndpoint[ZioStreams, Task]](
          page,
          choose,
          manifestForm,
          installPage,
          resetEndpoint
        )
      )
    )

object FakeAngbandApi:

  final case class Account(github: String, githubId: Long, what: String)

  private final case class Size(cols: Int, rows: Int) derives JsonDecoder

  /**
   * The cluster's boundary: what a profile may choose from.
   */
  val providerHosts = List("api.anthropic.com", "api.github.com", "github.com", "repo1.maven.org")
  val catalog       = List("CLAUDE_OAUTH", "GITHUB_APP_RO", "GITHUB_APP_RW", "MAVEN", "OTHER_KEY")

  /**
   * Two harnesses, each with its provider, so that the pages show the choice
   * and keep the two apart. The provider `other` is made up.
   */
  val harnesses =
    List(Harness("claude", Some(true), List("anthropic")), Harness("antigravity", Some(false), List("other")))

  private def credentialsOf(harness: String) = harnesses.find(_.name == harness).map(_.credentials).getOrElse(Nil)

  /**
   * Angband's configuration's: no one declared them.
   */
  val configured = List(
    Profile(
      "orca",
      "angband/orca:dev",
      List("GITHUB_APP_RW", "MAVEN"),
      None,
      List("github.com", "api.github.com", "repo1.maven.org"),
      "10Gi",
      None,
      Some(true),
      None,
      Some(List("harness")),
      Some("claude"),
      Some(List("anthropic"))
    ),
    Profile(
      "repo-rw",
      "example.org/agent:1",
      List("GITHUB_APP_RW"),
      Some(List("GITHUB_APP_RW")),
      List("github.com", "api.github.com"),
      "1Gi",
      Some(List(ProfileEnv("GH_TOKEN", "ANGBAND_PH_GITHUB_APP_RW"))),
      Some(false),
      None,
      Some(List("harness", "image", "workspaceSize")),
      Some("claude"),
      Some(List("anthropic"))
    )
  )

  /**
   * An old catalog's own installation (step 17: no link, its detail says so),
   * and two a cluster admin applied by hand.
   */
  val knownOrganizations = List(
    Organization(
      "angband-e2e",
      managed = false,
      "ready",
      detail = Some("the catalog's own installation, and the catalog's Anthropic organization: an old catalog")
    ),
    Organization(
      "angband",
      managed = false,
      "ready",
      app = Some("Iv1.angband"),
      installationId = Some("4242"),
      anthropic = Some(AnthropicLink(state = "none")),
      google = Some(GoogleLink(state = "none"))
    ),
    Organization(
      "org-b",
      managed = false,
      "ready",
      app = Some("Iv1.orgb"),
      installationId = Some("4343"),
      anthropic = Some(AnthropicLink(state = "none")),
      google = Some(GoogleLink(state = "none"))
    )
  )

  /**
   * What Angband's GitHub App reaches, by owner. In `angband`, any other name
   * does too: the specs make some up.
   */
  val reached: Map[String, List[String]] = Map(
    "angband" -> List(
      "alices-tools",
      "beacon",
      "compass",
      "grond",
      "harbor",
      "lantern",
      "orca",
      "palantir",
      "quill",
      "silmaril"
    ),
    "org-b" -> List("angband-spike", "Tools")
  )

  val knownAnthropic = List(
    AnthropicOrganization("acme", "ready"),
    AnthropicOrganization("other", "refused", detail = Some("Refused: Anthropic refused the exchange"))
  )

  val knownGoogle = List(
    GoogleCloudProject("gemini-dev", "ready"),
    GoogleCloudProject("gemini-old", "refused", detail = Some("Refused: Google refused the exchange: invalid_target"))
  )

  /**
   * An image by its full name, as angband-api keeps it: near enough for names
   * without a digest.
   */
  private def fullImage(image: String): String =
    val first = image.takeWhile(_ != '/')
    val name  =
      if image.contains('/') && first.exists(c => c == '.' || c == ':') then image
      else if image.contains('/') then s"docker.io/$image"
      else s"docker.io/library/$image"
    if name.lastIndexOf(':') > name.lastIndexOf('/') then name else s"$name:latest"

  private def inspected(image: String, managed: Boolean): AgentImage =
    val full  = fullImage(image)
    val name  = full.drop(full.lastIndexOf('/') + 1).toLowerCase.replaceAll("[^a-z0-9]+", "-")
    val known = AgentImage(f"$name-${full.hashCode}%08x", full, managed, "ready")
    if full.contains("broken") then
      known.copy(state = "refused", detail = Some("it isn't an agent image: it has no /usr/share/angband/contract"))
    else
      known.copy(
        contract = Some(2),
        harnesses = Some(
          if full.contains("both") then List("antigravity", "claude")
          else if full.contains("antigravity") then List("antigravity")
          else List("claude")
        ),
        digest = Some("sha256:" + "%08x".format(full.hashCode) * 8),
        inspectedAt = Some(OffsetDateTime.parse("2026-12-31T10:00:00Z"))
      )

  /**
   * The registries the configuration allows.
   */
  private val registries = List("docker.io/", "example.org/", "ghcr.io/")

  val defaultImages = Map("claude" -> "example.org/agent:1", "antigravity" -> "example.org/agent-antigravity:1")

  val knownImages = List(
    inspected("angband/orca:dev", managed = false),
    inspected("example.org/agent:1", managed = false),
    inspected("example.org/agent-antigravity:1", managed = false),
    inspected("ghcr.io/acme/agent-broken:1", managed = true)
  )

  val alice = Account("alice", 90001, "an admin")
  val bob   = Account("bob", 90002, "a user")
  val carol = Account("carol", 90003, "suspended")
  val dan   = Account("dan", 90004, "nobody yet")
  val erin  = Account("erin", 90005, "nobody yet")

  private val accounts = List(alice, bob, carol, dan, erin)

  def idOf(githubId: Long): UUID = UUID.nameUUIDFromBytes(githubId.toString.getBytes(UTF_8))

  final case class Happened(user: UUID, agent: String, decision: Decision)

  final case class State(
    users: List[User],
    tokens: Map[String, UUID] = Map.empty,
    codes: Map[String, (Account, String)] = Map.empty,
    down: Boolean = false,
    agents: Map[UUID, List[Agent]] = Map.empty,
    decisions: List[Happened] = Nil,
    followers: Int = 0,
    runs: Map[UUID, List[Run]] = Map.empty,
    organizationRuns: List[Run] = Nil,
    outputs: Map[String, Vector[String]] = Map.empty,
    cuts: Int = 0,
    repositories: List[DeclaredRepository] = Nil,
    held: Boolean = false,
    pace: Duration = Duration.Zero,
    kept: Set[String] = Set.empty,
    flooded: Long = 0,
    preferences: Map[UUID, Map[String, String]] = Map.empty,
    secrets: Map[(UUID, String), (String, OffsetDateTime)] = Map.empty,
    profiles: List[Profile] = configured,
    organizations: List[Organization] = knownOrganizations,
    anthropic: List[AnthropicOrganization] = knownAnthropic,
    google: List[GoogleCloudProject] = knownGoogle,
    images: List[AgentImage] = knownImages,
    onboardings: Map[String, OrganizationStart] = Map.empty,
    setupUrls: Map[String, String] = Map.empty,
    keys: Set[String] = Set.empty, // the organizations whose App's key the store has
    scenario: Scenario = Scenario.Default
  ):
    private def known(owner: String) = organizations.find(_.owner.equalsIgnoreCase(owner))

    /**
     * Who may onboard `owner`: its accepted onboarder, in time, or an admin one
     * Angband doesn't know.
     */
    private def mayMake(user: User, owner: String): Either[Problem, Unit] =
      known(owner) match
        case Some(o) if o.onboarder.contains(user.id) && o.state == "approved" => Right(())
        case Some(o) if o.onboarder.contains(user.id) && o.state == "expired"  =>
          Left(
            problem(
              409,
              "conflict",
              s"your approval for $owner is over (it lasts 1h0m0s): ask an admin to accept it again"
            )
          )
        case Some(o) if o.onboarder.contains(user.id) =>
          Left(problem(409, "conflict", s"$owner has its App already: install it, or ask an admin"))
        case _ if user.github != alice.github => Left(problem(403, "forbidden", "that's an admin's"))
        case Some(_)                          =>
          Left(problem(409, "conflict", s"Angband knows $owner already: remove it first, to onboard it again"))
        case None => Right(())

    def approveOrganization(owner: String, user: UUID, until: OffsetDateTime): (Either[Problem, Organization], State) =
      (users.find(_.id == user), known(owner)) match
        case (Some(u), _) if u.state != UserState.active =>
          (Left(problem(409, "conflict", s"$user isn't an active user")), this)
        case (None, _)                                                           => (Left(problem(409, "conflict", s"$user isn't an active user")), this)
        case (_, Some(o)) if o.state == "approved" && o.onboarder.contains(user) => (Right(o), this)
        case (_, Some(o)) if o.state == "approved"                               =>
          (Left(problem(409, "conflict", s"someone else was accepted to onboard $owner: remove it first")), this)
        case (_, Some(o)) if o.state != "expired" =>
          (Left(problem(409, "conflict", s"Angband knows $owner already: remove it first, to onboard it again")), this)
        case (Some(u), _) =>
          val o = Organization(owner, managed = true, "approved", onboarder = Some(user), expiresAt = Some(until))
          (
            Right(o),
            copy(
              organizations = organizations.filterNot(_.owner.equalsIgnoreCase(owner)) :+ o,
              users = users.map(x =>
                if x.id == u.id then x.copy(organizations = (owner.toLowerCase :: x.organizations).distinct.sorted)
                else x
              )
            )
          )

    def startOrganization(
      user: User,
      self: String,
      start: OrganizationStart
    ): (Either[Problem, OrganizationManifest], State) =
      mayMake(user, start.owner) match
        case Left(refused) => (Left(refused), this)
        case Right(_)      => starting(self, start)

    private def starting(self: String, start: OrganizationStart): (Either[Problem, OrganizationManifest], State) =
      val onboarding = s"angorg1.${start.owner}.${onboardings.size + 1}"
      val name       = start.appName.getOrElse(s"angband-${start.owner.toLowerCase}")
      val manifest   = zio.json.ast.Json
        .Obj(
          "name"         -> zio.json.ast.Json.Str(name),
          "url"          -> zio.json.ast.Json.Str("https://web.example"),
          "redirect_url" -> zio.json.ast.Json.Str(start.redirectUrl),
          "setup_url"    -> zio.json.ast.Json.Str(start.setupUrl.getOrElse(""))
        )
        .toJson
      (
        Right(
          OrganizationManifest(
            s"$self/organizations/${start.owner}/settings/apps/new?state=$onboarding",
            manifest,
            onboarding
          )
        ),
        copy(onboardings = onboardings + (onboarding -> start))
      )

    def finishOrganization(
      user: User,
      self: String,
      owner: String,
      app: OrganizationApp
    ): (Either[Problem, Organization], State) =
      onboardings.get(app.state) match
        case Some(start) if start.owner == owner && app.code == s"c-$owner" =>
          mayMake(user, owner) match
            case Left(refused)                       => (Left(refused), this)
            case Right(_) if keys(owner.toLowerCase) =>
              (
                Left(
                  problem(
                    409,
                    "conflict",
                    s"the secret store has a key for $owner already: an admin deletes it on the organization's page"
                  )
                ),
                this
              )
            case Right(_) =>
              val slug = start.appName.getOrElse(s"angband-${owner.toLowerCase}")
              val o    = Organization(
                owner,
                managed = true,
                "installing",
                app = Some(s"Iv23.$slug"),
                installUrl = Some(s"$self/apps/$slug/installations/new"),
                anthropic = Some(AnthropicLink(state = "none")),
                google = Some(GoogleLink(state = "none")),
                onboarder = known(owner).flatMap(_.onboarder)
              )
              (
                Right(o),
                copy(
                  organizations = organizations.filterNot(_.owner.equalsIgnoreCase(owner)) :+ o,
                  onboardings = onboardings.updated(app.state, start.copy(owner = s"used:$owner")),
                  setupUrls = setupUrls ++ start.setupUrl.map(slug -> _),
                  keys = keys + owner.toLowerCase
                )
              )
        case Some(used) if used.owner == s"used:$owner" => // as the API does: its object is there
          (Left(problem(409, "conflict", s"Angband knows $owner already: remove it first, to onboard it again")), this)
        case Some(_) =>
          (
            Left(
              problem(400, "login_expired", "GitHub refused the code: used already, or over an hour old. Start again")
            ),
            this
          )
        case None => (Left(problem(400, "login_expired", "this onboarding is over, or isn't yours: start again")), this)

    private def managed(owner: String): Either[Problem, Organization] =
      known(owner) match
        case None                  => Left(problem(404, "not_found", s"Angband doesn't know $owner"))
        case Some(o) if !o.managed =>
          Left(problem(409, "conflict", s"$owner wasn't onboarded here: an operator changes it by hand"))
        case Some(o) => Right(o)

    def installOrganization(user: User, owner: String, id: String): (Either[Problem, Organization], State) =
      val theirs = known(owner).exists(o => o.onboarder.contains(user.id) && o.state == "installing")
      (if theirs || user.github == alice.github then managed(owner)
       else Left(problem(403, "forbidden", "that's an admin's"))) match
        case Left(p)  => (Left(p), this)
        case Right(o) =>
          val now = o.copy(state = "ready", installationId = Some(id), installUrl = None)
          (Right(now), copy(organizations = organizations.map(x => if x.owner == o.owner then now else x)))

    def linkOrganization(owner: String, name: Option[String]): (Either[Problem, Organization], State) =
      (known(owner), name.map(n => anthropicListed.find(_.name == n))) match
        case (None, _)                           => (Left(problem(404, "not_found", s"Angband doesn't know $owner")), this)
        case (Some(o), _) if o.anthropic.isEmpty =>
          (Left(problem(409, "conflict", s"$owner is the catalog's own installation")), this)
        case (_, Some(None)) =>
          (Left(problem(409, "conflict", s"Angband knows no Anthropic organization ${name.get}")), this)
        case (_, Some(Some(a))) if a.state != "ready" =>
          (Left(problem(409, "conflict", s"the Anthropic organization ${a.name} isn't ready (${a.state})")), this)
        case (Some(o), _) =>
          val linked =
            o.copy(anthropic = Some(name.fold(AnthropicLink(state = "none"))(n => AnthropicLink(Some(n), "ready"))))
          (Right(linked), copy(organizations = organizations.map(x => if x.owner == o.owner then linked else x)))

    /** The Anthropic organizations, with the organizations linked to each. */
    def anthropicListed: List[AnthropicOrganization] =
      anthropic.map(a =>
        a.copy(linkedBy = organizations.filter(_.anthropic.flatMap(_.name).contains(a.name)).map(_.owner))
      )

    def addAnthropic(add: AnthropicOrganizationNew): (Either[Problem, AnthropicOrganization], State) =
      if anthropic.exists(_.name == add.name) then
        (
          Left(
            problem(
              409,
              "conflict",
              s"Angband knows an Anthropic organization ${add.name} already: choose another name"
            )
          ),
          this
        )
      else if !add.federationRuleId.startsWith("fdrl_") then
        (Left(problem(400, "invalid", "federationRuleId: its federation rule's ID, fdrl_…")), this)
      else
        val checked =
          if add.federationRuleId.startsWith("fdrl_refused") then
            AnthropicOrganization(
              add.name,
              "refused",
              managed = true,
              detail = Some("Refused: Anthropic refused the exchange: no federation rule trusts this cluster")
            )
          else AnthropicOrganization(add.name, "ready", managed = true)
        (Right(AnthropicOrganization(add.name, "checking", managed = true)), copy(anthropic = anthropic :+ checked))

    def removeAnthropic(name: String): (Either[Problem, Unit], State) =
      anthropicListed.find(_.name == name) match
        case None                  => (Left(problem(404, "not_found", s"Angband knows no Anthropic organization $name")), this)
        case Some(a) if !a.managed =>
          (Left(problem(409, "conflict", s"$name wasn't added here: an operator removes it by hand")), this)
        case Some(a) if a.linkedBy.nonEmpty =>
          (Left(problem(409, "conflict", s"$name is linked by ${a.linkedBy.mkString(", ")}: unlink it first")), this)
        case Some(_) => (Right(()), copy(anthropic = anthropic.filterNot(_.name == name)))

    def linkGoogle(owner: String, name: Option[String]): (Either[Problem, Organization], State) =
      (known(owner), name.map(n => googleListed.find(_.name == n))) match
        case (None, _)                        => (Left(problem(404, "not_found", s"Angband doesn't know $owner")), this)
        case (Some(o), _) if o.google.isEmpty =>
          (Left(problem(409, "conflict", s"$owner is the catalog's own installation")), this)
        case (_, Some(None)) =>
          (Left(problem(409, "conflict", s"Angband knows no Google Cloud project ${name.get}")), this)
        case (_, Some(Some(p))) if p.state != "ready" =>
          (Left(problem(409, "conflict", s"the Google Cloud project ${p.name} isn't ready (${p.state})")), this)
        case (Some(o), _) =>
          val linked = o.copy(google = Some(name.fold(GoogleLink(state = "none"))(n => GoogleLink(Some(n), "ready"))))
          (Right(linked), copy(organizations = organizations.map(x => if x.owner == o.owner then linked else x)))

    /** The Google Cloud projects, with the organizations linked to each. */
    def googleListed: List[GoogleCloudProject] =
      google.map(p => p.copy(linkedBy = organizations.filter(_.google.flatMap(_.name).contains(p.name)).map(_.owner)))

    def addGoogle(add: GoogleCloudProjectNew): (Either[Problem, GoogleCloudProject], State) =
      if google.exists(_.name == add.name) then
        (
          Left(
            problem(409, "conflict", s"Angband knows a Google Cloud project ${add.name} already: choose another name")
          ),
          this
        )
      else
        val checked =
          if add.provider == "refused" then
            GoogleCloudProject(
              add.name,
              "refused",
              managed = true,
              detail = Some("Refused: Google refused the exchange: invalid_target")
            )
          else GoogleCloudProject(add.name, "ready", managed = true)
        (Right(GoogleCloudProject(add.name, "checking", managed = true)), copy(google = google :+ checked))

    def removeGoogle(name: String): (Either[Problem, Unit], State) =
      googleListed.find(_.name == name) match
        case None                  => (Left(problem(404, "not_found", s"Angband knows no Google Cloud project $name")), this)
        case Some(p) if !p.managed =>
          (Left(problem(409, "conflict", s"$name wasn't added here: an operator removes it by hand")), this)
        case Some(p) if p.linkedBy.nonEmpty =>
          (Left(problem(409, "conflict", s"$name is linked by ${p.linkedBy.mkString(", ")}: unlink it first")), this)
        case Some(_) => (Right(()), copy(google = google.filterNot(_.name == name)))

    /** The images, with the profiles whose agents run each. Enforced. */
    def imageList: AgentImageList =
      val byImage = profiles.groupMap(p => fullImage(p.image))(_.name)
      AgentImageList(
        images.map(i => i.copy(profiles = byImage.getOrElse(i.image, Nil).sorted)).sortBy(_.image),
        (byImage -- images.map(_.image)).toList.sortBy(_._1).map((i, by) => UnlistedImage(i, by.sorted)),
        enforced = true
      )

    private def beingInspected(i: AgentImage) = AgentImage(i.name, i.image, i.managed, "inspecting")

    def addImage(image: String): (Either[Problem, AgentImage], State) =
      val full = fullImage(image)
      if full.exists(_.isWhitespace) then (Left(problem(400, "invalid", s"\"$image\" is not an image's name")), this)
      else if !registries.exists(full.startsWith) then
        (Left(problem(400, "invalid", s"the image $full is from no registry the configuration allows")), this)
      else if images.exists(_.image == full) then
        (Left(problem(409, "conflict", s"$full is there already: inspect it again if it changed")), this)
      else
        val found = inspected(full, managed = true)
        (Right(beingInspected(found)), copy(images = images :+ found))

    def inspectImage(name: String): (Either[Problem, AgentImage], State) =
      imageList.images.find(_.name == name) match
        case None    => (Left(problem(404, "not_found", s"no image $name in the list")), this)
        case Some(i) => (Right(beingInspected(i).copy(profiles = i.profiles)), this)

    def removeImage(name: String): (Either[Problem, Unit], State) =
      imageList.images.find(_.name == name) match
        case None                  => (Left(problem(404, "not_found", s"no image $name in the list")), this)
        case Some(i) if !i.managed =>
          (Left(problem(409, "conflict", s"${i.image} wasn't added here: it's Angband's configuration's")), this)
        case Some(i) if i.profiles.nonEmpty =>
          (
            Left(
              problem(
                409,
                "conflict",
                s"${i.image} is the image of ${i.profiles.mkString(", ")}: give them another first"
              )
            ),
            this
          )
        case Some(_) => (Right(()), copy(images = images.filterNot(_.name == name)))

    /** Why a profile of this harness can't have the image. */
    private def imageRefused(image: String, harness: String): Option[String] =
      val full = fullImage(image)
      images.find(_.image == full) match
        case None                                                => Some(s"image $full isn't one agents may run: an admin adds it")
        case Some(i) if i.state != "ready"                       => Some(s"image $full was refused: ${i.detail.mkString}")
        case Some(i) if !i.harnesses.exists(_.contains(harness)) =>
          Some(s"image $full doesn't have the harness $harness")
        case _ => None

    def deleteKey(owner: String): (Either[Problem, Unit], State) =
      if known(owner).isDefined then
        (Left(problem(409, "conflict", s"$owner is still in Angband: remove it first, then its key")), this)
      else if !keys(owner.toLowerCase) then
        (Left(problem(404, "not_found", s"the secret store has no key for $owner")), this)
      else (Right(()), copy(keys = keys - owner.toLowerCase))

    def removeOrganization(owner: String): (Either[Problem, Unit], State) =
      managed(owner) match
        case Left(p)  => (Left(p), this)
        case Right(o) =>
          // An approval goes with the grant that came with it.
          val approval = o.state == "approved" || o.state == "expired"
          val kept     = users.map(u =>
            if approval && o.onboarder.contains(u.id) then
              u.copy(organizations = u.organizations.filterNot(_ == o.owner.toLowerCase))
            else u
          )
          (Right(()), copy(organizations = organizations.filterNot(_.owner == o.owner), users = kept))

    private def defaultImage(d: ProfileDeclaration) = defaultImages(d.harness.getOrElse("claude"))

    /**
     * As angband-api refuses: the configuration's, a host or a secret outside
     * the boundary, and one a trigger uses.
     */
    def declareProfile(admin: User, name: String, d: ProfileDeclaration): (Either[Problem, Profile], State) =
      val secrets = d.secrets.getOrElse(Nil)
      if profiles.exists(p => p.name == name && p.declaredBy.isEmpty) then
        (Left(problem(409, "conflict", s"profile $name comes from Angband's configuration: change it there")), this)
      else if d.hosts.exists(h => !providerHosts.contains(h)) then
        (
          Left(
            problem(
              400,
              "invalid",
              s"hosts: ${d.hosts.filterNot(providerHosts.contains).mkString(", ")} is no provider's"
            )
          ),
          this
        )
      else if secrets.exists(x => !catalog.contains(x)) then
        (
          Left(
            problem(
              400,
              "invalid",
              s"secrets: ${secrets.filterNot(catalog.contains).mkString(", ")} isn't in the catalog"
            )
          ),
          this
        )
      else if d.harness.exists(h => !harnesses.exists(_.name == h)) then
        (Left(problem(400, "invalid", s"no harness ${d.harness.mkString} (the cluster has claude, antigravity)")), this)
      else if d.triggers.contains(true) && secrets.contains("CLAUDE_OAUTH") then
        (
          Left(problem(400, "invalid", "CLAUDE_OAUTH is a person's secret: a profile triggers may use holds none")),
          this
        )
      else if imageRefused(d.image.getOrElse(defaultImage(d)), d.harness.getOrElse("claude")).isDefined then
        (
          Left(
            problem(
              400,
              "invalid",
              imageRefused(d.image.getOrElse(defaultImage(d)), d.harness.getOrElse("claude")).mkString
            )
          ),
          this
        )
      else
        val harness = d.harness.getOrElse("claude")
        val p       = Profile(
          name,
          d.image.getOrElse(defaultImage(d)),
          secrets,
          d.repositoryScoped,
          d.hosts,
          d.workspaceSize.getOrElse("1Gi"),
          d.env,
          Some(d.triggers.contains(true)),
          Some(admin.github),
          Some(
            Option.when(d.harness.isEmpty)("harness").toList ++ Option.when(d.image.isEmpty)("image") ++
              Option.when(d.workspaceSize.isEmpty)("workspaceSize")
          ),
          Some(harness),
          Some(credentialsOf(harness))
        )
        (Right(p), copy(profiles = profiles.filterNot(_.name == name) :+ p))

    def removeProfile(name: String): (Either[Problem, Unit], State) =
      profiles.find(_.name == name) match
        case None                            => (Left(problem(404, "not_found", s"no profile $name")), this)
        case Some(p) if p.declaredBy.isEmpty =>
          (Left(problem(409, "conflict", s"profile $name comes from Angband's configuration: remove it there")), this)
        case Some(_)
            if repositories.exists(r => r.profile.contains(name) || r.triggers.exists(_.profile.contains(name))) =>
          (Left(problem(409, "conflict", s"profile $name can't be removed: a repository's triggers use it")), this)
        case Some(_) => (Right(()), copy(profiles = profiles.filterNot(_.name == name)))

    /**
     * A credential asked for that the profile's harness doesn't use.
     */
    def foreign(wanted: AgentStart): Option[String] =
      val used = profileOf(wanted).flatMap(_.credentials)
      wanted.credentials.getOrElse(Map.empty).keys.find(p => used.exists(!_.contains(p)))

    def harnessOf(wanted: AgentStart): Option[String] = profileOf(wanted).flatMap(_.harness)

    private def profileOf(wanted: AgentStart) = profiles.find(_.name == wanted.profile.getOrElse("repo-rw"))

    def personalSecretOf(user: User, name: String): PersonalSecret =
      PersonalSecret(name, secrets.get((user.id, name)).map(_._2))

    def changing(user: User, agent: String)(f: Agent => Agent): State =
      copy(agents = agents.updated(user.id, agentsOf(user).map(a => if a.name == agent then f(a) else a)))

    def declaring(r: DeclaredRepository): State =
      copy(repositories = repositories.filterNot(_.repository.equalsIgnoreCase(r.repository)) :+ r)

    /**
     * As angband-api, before GitHub is asked: an organization that is ready,
     * and granted.
     */
    def mayWorkIn(user: User, owner: String): Either[Problem, Unit] =
      if !known(owner).exists(_.state == "ready") then
        Left(problem(409, "conflict", s"Angband isn't installed on $owner"))
      else if !user.organizations.contains(owner.toLowerCase) then
        Left(
          problem(
            403,
            "forbidden",
            s"an admin hasn't granted you $owner: ask one (angband users organizations ${user.github} $owner grant)"
          )
        )
      else Right(())

    /**
     * The repository, as GitHub spells it, if the App reaches it (`reached`).
     */
    private def onGitHub(user: User, name: String): Either[Problem, String] =
      val (owner, repo) = name.splitAt(name.indexOf('/'))
      mayWorkIn(user, owner).flatMap(_ =>
        reached
          .getOrElse(owner.toLowerCase, Nil)
          .find(_.equalsIgnoreCase(repo.drop(1)))
          .map(known => s"${owner.toLowerCase}/$known")
          .orElse(Option.when(owner.equalsIgnoreCase("angband"))(name))
          .toRight(problem(409, "conflict", s"Angband's GitHub App has no access to $name"))
      )

    /**
     * Everyone writes them, and is their admin, but of those named `alices-`:
     * only Alice does.
     */
    private def alices(user: User, name: String) = name.contains("/alices-") && user.github != alice.github

    def mayDeclare(user: User, name: String): Either[Problem, String] =
      onGitHub(user, name)
        .filterOrElse(!alices(user, _), problem(403, "forbidden", s"you aren't an admin of $name on GitHub"))
        .filterOrElse(
          full => !repositories.exists(_.repository.equalsIgnoreCase(full)),
          problem(409, "conflict", s"$name is declared already")
        )

    def mayStart(user: User, name: String, profile: Option[String]): Either[Problem, String] =
      profile.filterNot(p => profiles.exists(_.name == p)) match
        case Some(unknown) => Left(problem(400, "invalid", s"no profile \"$unknown\""))
        case None          =>
          onGitHub(user, name).filterOrElse(
            !alices(user, _),
            problem(403, "forbidden", s"you have read access to $name on GitHub; this agent needs write")
          )

    def declare(user: User, name: String, wanted: RepositoryTriggers): (Either[Problem, DeclaredRepository], State) =
      mayDeclare(user, name) match
        case Left(refused) => (Left(refused), this)
        case Right(full)   =>
          written(
            user,
            DeclaredRepository(full, Nil, "", Nil, None, Some(user.github), createdAt = Some(since)),
            wanted
          )

    def change(user: User, name: String, wanted: RepositoryTriggers): (Either[Problem, DeclaredRepository], State) =
      changeable(user, name) match
        case Left(refused)                                    => (Left(refused), this)
        case Right(r) if wanted.triggers.isEmpty && r.isGoing => (Left(going(r)), this)
        case Right(r)                                         => written(user, r, wanted)

    def remove(user: User, name: String): (Either[Problem, Unit], State) =
      changeable(user, name) match
        case Left(refused)         => (Left(refused), this)
        case Right(r) if r.isGoing => (Left(going(r)), this)
        case Right(r)              => (Right(()), copy(repositories = repositories.filterNot(_ == r)))

    private def written(user: User, r: DeclaredRepository, wanted: RepositoryTriggers) =
      if user.github != alice.github && wanted.triggers.exists(_.runAs != TriggerRunAs.Labeller) then
        (Left(problem(403, "forbidden", "only an Angband admin may declare the organization's access")), this)
      else
        val now = r.copy(
          triggers = wanted.triggers.map(t => RepositoryTrigger(t.label, t.command, t.profile, Some(t.runAs.word))),
          profile = wanted.profile,
          state = if wanted.triggers.isEmpty then "idle" else "watched"
        )
        (Right(now), declaring(now))

    private def changeable(user: User, name: String): Either[Problem, DeclaredRepository] =
      repositories
        .find(_.repository.equalsIgnoreCase(name))
        .toRight(problem(404, "not_found", s"$name isn't declared"))
        .filterOrElse(
          r => user.github == alice.github || r.declaredBy.contains(user.github),
          problem(403, "forbidden", s"$name isn't yours to change")
        )
        .filterOrElse(_.declaredBy.isDefined, problem(409, "conflict", s"$name comes from Angband's configuration"))

    private def going(r: DeclaredRepository) =
      problem(409, "conflict", s"${r.repository} has a run going (issue #${r.running.mkString(", #")})")

    def runsOf(user: User, owner: RunOwner): Either[Problem, List[Run]] = owner match
      case RunOwner.Me                                          => Right(runs.getOrElse(user.id, Nil))
      case RunOwner.Organization if user.github == alice.github => Right(organizationRuns)
      case RunOwner.Organization                                =>
        Left(problem(403, "forbidden", "the organization's runs are for Angband's admins"))

    def runOf(user: User, owner: RunOwner, name: String): Either[Problem, Run] =
      runsOf(user, owner).flatMap(_.find(_.name == name).toRight(problem(404, "not_found", s"no run $name")))

    def isOver(run: String): Boolean =
      (organizationRuns ++ runs.values.flatten)
        .find(_.name == run)
        .forall(r => r.state != "running" && r.state != "pending")

    def agentsOf(user: User): List[Agent] = agents.getOrElse(user.id, Nil)

    def agentOf(user: User, name: String): Either[Problem, Agent] =
      agentsOf(user).find(_.name == name).toRight(problem(404, "not_found", s"you have no agent $name"))

    def following(more: Int): State = copy(followers = followers + more)

    /**
     * As angband-api: a token is worth nothing once its user is suspended or
     * removed, and only a login says which.
     */
    def who(token: String): Either[Problem, User] =
      tokens
        .get(token)
        .flatMap(id => users.find(_.id == id))
        .filterNot(_.state == UserState.suspended)
        .toRight(problem(401, "unauthenticated", "log in"))

    def admin(token: String): Either[Problem, User] =
      who(token).filterOrElse(_.github == alice.github, problem(403, "forbidden", "that's an admin's"))

  extension (r: DeclaredRepository) private def isGoing: Boolean = r.running.nonEmpty

  /**
   * The `reason` of a run whose output isn't there any more.
   */
  val gone = "its pod is gone"

  /**
   * A problem as angband-api has them: a status and a code its contract pairs
   * (`ContractCheck`), even in a stream, which isn't checked on its way out.
   */
  private def problem(status: Int, code: String, detail: String) =
    require(
      ContractCheck.codesByStatus.get(status).exists(_.contains(code)),
      s"angband-api's contract has no $code for $status"
    )
    Problem(code, status, code, Some(detail))

  private def meOf(user: User, s: State) =
    // Alice has a choice of her own.
    val first = if user.github == alice.github then Map("anthropic" -> "personal") else Map.empty
    Me(
      user.id,
      user.github,
      user.state,
      Preferences(s.preferences.getOrElse(user.id, first)),
      user.federated,
      user.organizations
    )

  private val providers = CredentialProviderList(
    List(
      CredentialProvider(
        "anthropic",
        "federated",
        List(
          CredentialChoice("federated", "ANTHROPIC_WIF", List("api.anthropic.com")),
          CredentialChoice("personal", "CLAUDE_OAUTH", List("api.anthropic.com"), Some(true))
        )
      ),
      CredentialProvider(
        "other",
        "personal",
        List(CredentialChoice("personal", "OTHER_KEY", List("repo1.maven.org"), Some(true)))
      )
    )
  )

  /**
   * The secrets each user has their own value of.
   */
  val personal: List[String] = List("CLAUDE_OAUTH", "NPM_TOKEN", "OTHER_KEY")

  private[fake] def userOf(a: Account, state: String) =
    User(idOf(a.githubId), a.github, a.githubId, state, createdAt = Some(since))

  /**
   * Those an admin granted them.
   */
  private[fake] def workingIn(user: User, organizations: String*) = user.copy(organizations = organizations.toList)

  /**
   * When everything here was made: the contract has a time on users and
   * repositories, and the pages don't show it.
   */
  private[fake] val since = OffsetDateTime.parse("2026-12-01T09:00:00Z")

  /**
   * Alice and Bob, who work in `angband`, and Carol, suspended: Dan and Erin
   * are nobody yet.
   */
  private[fake] def defaultUsers =
    List(
      workingIn(userOf(alice, UserState.active), "angband"),
      workingIn(userOf(bob, UserState.active), "angband"),
      userOf(carol, UserState.suspended)
    )

  def agentOf(
    name: String,
    repository: String,
    state: String = "ready",
    expiresAt: Option[OffsetDateTime] = None,
    harness: Option[String] = Some("claude")
  ): Agent =
    Agent(name, repository, state, None, Grant("accepted", None, expiresAt), Workspace("ready"), harness)

  private def make(self: UIO[String], callback: String): UIO[FakeAngbandApi] =
    Hub
      .unbounded[Happened]
      .flatMap(live =>
        Ref.Synchronized
          .make(
            State(defaultUsers)
          )
          .map(FakeAngbandApi(self, callback, _, live))
      )

  private def address(port: Int) = s"http://127.0.0.1:$port"

  /**
   * On a port of its own, with the client's configuration for it.
   */
  def layer(callback: String): TaskLayer[FakeAngbandApi & AngbandClientConfig] =
    Server.defaultWith(_.binding("127.0.0.1", 0)) >>> ZLayer.fromZIOEnvironment {
      for
        server <- ZIO.service[Server]
        fake   <- make(server.port.map(address), callback)
        _      <- server.install(fake.routes)
        port   <- server.port // once it listens, which installing the routes starts
      yield ZEnvironment(fake, AngbandClientConfig(sttp.model.Uri.unsafeParse(address(port)), "test"))
    }

  /**
   * For the development server: `scripts/fake-api.sh`, or its image in
   * `docker-compose.yml`. It listens on `bind`, but the browser reaches it at
   * `http://localhost:<port>`, the address its GitHub page gives.
   */
  def serve(
    port: Int,
    callback: String,
    bind: String = "127.0.0.1",
    scenario: Scenario = Scenario.Default
  ): Task[Nothing] =
    for
      fake <- make(ZIO.succeed(s"http://localhost:$port"), callback)
      _    <- Console.printLine(
             s"Not angband-api, not GitHub: http://localhost:$port, back to $callback, scenario ${scenario.name}"
           )
      _ <- fake.reset(Some(scenario)) *> fake.pace(2.seconds)
      _ <-
        ZIO
          .foreachDiscard(requests)(d =>
            ZIO.sleep(2.seconds) *> Clock.currentDateTime.flatMap(at => fake.decide(alice, "orca", d.copy(time = at)))
          )
          .forever
          .fork
      _ <- ZIO
             .foreachDiscard(LazyList.from(1))(n =>
               fake.write("orca-x7k2p", s"step $n: \u001b[32mok\u001b[0m\n") *> ZIO.sleep(1.second)
             )
             .fork
      end <- Server.serve(fake.routes).provide(Server.defaultWith(_.binding(bind, port)))
    yield end

/**
 * Agents and requests to look at, for `serve`.
 */
private[fake] def samples(fake: FakeAngbandApi, now: OffsetDateTime): UIO[Unit] =
  agentSamples(fake, now) *> runSamples(fake, now) *> repositorySamples(fake)

/**
 * One from the configuration, and Alice's, declared with the command line and
 * busy.
 */
private def repositorySamples(fake: FakeAngbandApi): UIO[Unit] =
  val implement =
    RepositoryTrigger("angband:implement", List("orca", "run", "implement_tested", "{{.Task}}"), Some("orca"))
  fake.declare(None, "angband/palantir", implement.copy(runAs = Some("federated"))) *>
    fake.declare(Some(FakeAngbandApi.alice), "angband/orca", implement.copy(runAs = Some("labeller"))) *>
    fake.running("angband/orca", 42)

private def runSamples(fake: FakeAngbandApi, now: OffsetDateTime): UIO[Unit] =
  val issue                                                    = Some(RunTrigger("angband:implement", 42))
  def run(name: String, state: String, ago: Long, lasted: Int) =
    Run(name, "angband/orca", state, Some(now.minusMinutes(ago)), Some(lasted), harness = Some("claude"))
  fake.runs(
    FakeAngbandApi.alice,
    run("orca-9q4zd", "succeeded", 1500, 754).copy(exitCode = Some(0), trigger = issue),
    run("orca-m2c8v", "failed", 90, 31).copy(exitCode = Some(1)),
    run("orca-h5t0s", "deadlineExceeded", 80, 3600).copy(reason = Some(FakeAngbandApi.gone)),
    run("orca-x7k2p", "running", 2, 120).copy(trigger = issue),
    Run("silmaril-b3w6n", "angband/silmaril", "pending", harness = Some("antigravity"))
  ) *>
    fake.organizationRuns(
      run("palantir-58c2k", "succeeded", 300, 412).copy(exitCode = Some(0), trigger = issue),
      run("palantir-t6r1w", "running", 4, 240).copy(trigger = issue)
    ) *>
    fake.write("palantir-58c2k", "Cloning angband/orca\nAll 41 tests pass.\n") *>
    fake.write("palantir-t6r1w", "Cloning angband/orca\n") *>
    fake.write(
      "orca-9q4zd",
      "Cloning angband/orca\nAll 41 tests pass.\nOpened https://github.com/angband/orca/pull/43\n"
    ) *>
    fake.write("orca-m2c8v", "Cloning angband/orca\n<b>error</b>: one test failed\n" + "a long line " * 40 + "\n")

private def agentSamples(fake: FakeAngbandApi, now: OffsetDateTime): UIO[Unit] =
  import FakeAngbandApi.*
  val orca = agentOf("orca", "angband/orca", expiresAt = Some(now.plusHours(7)))
  fake.agents(
    alice,
    orca,
    agentOf("silmaril", "angband/silmaril", "starting", harness = Some("antigravity"))
      .copy(detail = Some("pulling its image")),
    // From before Angband recorded harnesses.
    agentOf("palantir", "angband/palantir", expiresAt = Some(now.minusMinutes(20)), harness = None),
    agentOf("grond", "angband/grond", "failing").copy(
      detail = Some("its image doesn't exist"),
      grant = Grant("refused", Some("angband/grond isn't one of the GitHub App's repositories"), None)
    )
  )

private val requests: List[Decision] =
  val at = OffsetDateTime.parse("2026-01-01T00:00:00Z")
  List(
    Decision(at, "allow", "GET", "github.com", "/angband/orca.git/info/refs", secrets = Some(List("GITHUB_TOKEN"))),
    Decision(at, "allow", "POST", "api.anthropic.com", "/v1/messages", secrets = Some(List("ANTHROPIC_API_KEY"))),
    Decision(at, "allow", "GET", "repo1.maven.org", "/maven2/dev/zio/zio_3/maven-metadata.xml"),
    Decision(
      at,
      "deny",
      "GET",
      "repo1.maven.org",
      "/maven2/",
      reason = Some("host_not_allowed"),
      detail = Some("host repo1.maven.org not allowed for agent orca")
    ),
    Decision(
      at,
      "deny",
      "POST",
      "repo1.maven.org",
      "/collect",
      reason = Some("secret_wrong_host"),
      detail = Some("secret GITHUB_TOKEN not allowed for host repo1.maven.org"),
      leak = Some(true)
    )
  )

/**
 * `scripts/fake-api.sh`: its port is `FAKE_API_PORT` (8888 by default), and
 * GitHub's page sends the browser back to `ANGBAND_WEB_CALLBACK` (Vite's, by
 * default). It listens on `FAKE_API_BIND`, 127.0.0.1 by default: its image sets
 * 0.0.0.0, and docker-compose.yml publishes it on 127.0.0.1 only. It starts
 * with `FAKE_SCENARIO`'s data (`Scenario`): `default` by default.
 */
object FakeAngbandApiMain extends ZIOAppDefault:
  def run =
    for
      port <-
        ZIO
          .fromOption(
            sys.env.get("FAKE_API_PORT").orElse(Some("8888")).flatMap(_.toIntOption).filter(p => p > 0 && p < 65536)
          )
          .orElseFail(
            IllegalArgumentException(s"FAKE_API_PORT: a port number (1 to 65535), not ${sys.env("FAKE_API_PORT")}")
          )
      scenario <- ZIO
                    .fromEither(Scenario.named(sys.env.getOrElse("FAKE_SCENARIO", "default")))
                    .mapError(wrong => IllegalArgumentException(s"FAKE_SCENARIO: $wrong"))
      end <-
        FakeAngbandApi.serve(
          port,
          sys.env.getOrElse("ANGBAND_WEB_CALLBACK", "http://localhost:5173/login/callback"),
          sys.env.getOrElse("FAKE_API_BIND", "127.0.0.1"),
          scenario
        )
    yield end

/**
 * The random values and PKCE's `S256`, as angband-api computes them: the fake
 * doesn't use the server's own (a module the server's tests depend on can't
 * depend on the server).
 */
private object Pkce:
  private val rng     = java.security.SecureRandom()
  private val encoder = java.util.Base64.getUrlEncoder.withoutPadding

  /** 256 bits, in base64url. */
  val random: UIO[String] = ZIO.succeed {
    val bytes = new Array[Byte](32)
    rng.nextBytes(bytes)
    encoder.encodeToString(bytes)
  }

  def challenge(codeVerifier: String): String =
    encoder.encodeToString(
      java.security.MessageDigest
        .getInstance("SHA-256")
        .digest(codeVerifier.getBytes(java.nio.charset.StandardCharsets.US_ASCII))
    )
