package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.agentprofile as profiles
import dev.cheleb.angband.web.agentprofile.{AgentProfileServiceLive, SavedProfilesInMemory}
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.agent.StartServiceLive
import dev.cheleb.angband.web.config.ServerConfig
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.fake.FakeAngbandApi
import dev.cheleb.angband.web.fake.FakeAngbandApi.{alice, bob}
import dev.cheleb.angband.web.onboarding.*
import dev.cheleb.angband.web.organizationrequest.*
import dev.cheleb.angband.web.registration.*
import dev.cheleb.angband.web.session.*
import zio.*
import zio.http.{Response, Routes}
import zio.json.*
import zio.test.*

/**
 * A row goes once it's applied, and comes back when what is live goes
 * (plans/drafts-only.md): two systems, without a transaction. Here, what
 * happens when we stop between the two writes, or when someone else is there.
 */
object WaitingRowsSpec extends ZIOSpecDefault:

  /**
   * angband-api, with what happens just before and just after its next write.
   */
  private final class Disturbed(
    inner: AngbandClient,
    val before: Ref[Task[Unit]],
    val after: Ref[Task[Unit]],
    val old: Ref[Boolean]
  ) extends AngbandClient:
    export inner.{
      declareProfile as _,
      declareRepository as _,
      profiles as _,
      removeProfile as _,
      removeRepository as _,
      updateRepository as _,
      *
    }

    private def disturbing[A](write: IO[ApiFailure, A]): IO[ApiFailure, A] =
      val now = (what: Ref[Task[Unit]]) => what.getAndSet(ZIO.unit).flatten.mapError(ApiFailure.NoAnswer(_))
      now(before) *> write <* now(after)

    override def declareRepository(token: String, repository: RepositoryDeclaration) =
      disturbing(inner.declareRepository(token, repository))
    override def updateRepository(token: String, owner: String, repo: String, triggers: RepositoryTriggers) =
      disturbing(inner.updateRepository(token, owner, repo, triggers))
    override def removeRepository(token: String, owner: String, repo: String) =
      disturbing(inner.removeRepository(token, owner, repo))
    override def declareProfile(token: String, name: String, profile: ProfileDeclaration) =
      disturbing(inner.declareProfile(token, name, profile))
    override def removeProfile(token: String, name: String) = disturbing(inner.removeProfile(token, name))

    /**
     * An old one doesn't say what a profile leaves to the cluster.
     */
    override def profiles(token: String) =
      old.get.zipWith(inner.profiles(token))((isOld, all) =>
        if isOld then all.copy(profiles = all.profiles.map(_.copy(clusterDefaults = None))) else all
      )

  private val disturbed: RLayer[AngbandClientConfig, Disturbed] =
    AngbandClientLive.layer >>> ZLayer.fromZIO(
      for
        inner  <- ZIO.service[AngbandClient]
        before <- Ref.make[Task[Unit]](ZIO.unit)
        after  <- Ref.make[Task[Unit]](ZIO.unit)
        old    <- Ref.make(false)
      yield Disturbed(inner, before, after, old)
    )

  private val app = ZLayer.fromZIO(
    for
      api      <- HttpApi.endpoints
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield Server.routes(
      ServerConfig(8080, docs = false, Browser.origin),
      api,
      terminal = Onboard.routes(Browser.origin, sessions, angband)
    )
  )

  private val stops = ZIO.fail(RuntimeException("the server stops here"))

  private def before(what: Task[Unit]) = ZIO.serviceWithZIO[Disturbed](_.before.set(what))
  private def after(what: Task[Unit])  = ZIO.serviceWithZIO[Disturbed](_.after.set(what))

  private def signedIn(who: FakeAngbandApi.Account) =
    for
      api <- ZIO.service[FakeAngbandApi]
      b   <- ZIO.serviceWithZIO[Routes[Any, Response]](Browser.open)
      _   <- b.logIn(api, who)
    yield b

  private def labelled(label: String) =
    Settings(None, List(Trigger(label, List("orca"), Some("orca"), RunAs.labeller)))

  private val name = "angband/disturbed"

  private def one(b: Browser): Task[Repository] =
    b.get("/api/repositories")
      .map(_.body.fromJson[List[Repository]].toOption.flatMap(_.find(_.repository == name)))
      .someOrFail(RuntimeException(s"no $name"))

  private def save(b: Browser, settings: Settings, from: Option[Settings] = None) =
    b.post("/api/repositories", NewRepository(name, settings, from).toJson)

  private def path(r: Repository) = r.saved.fold("")(s => s"/api/repositories/${s.id}")

  private def up(b: Browser) = one(b).flatMap(r => b.post(s"${path(r)}/up"))

  private def down(b: Browser) = b.post("/api/repositories/down", LiveRepository(name).toJson)

  private val repositories = List(
    test("stopped once it's up, before the row goes: the next list drops it") {
      for
        bobs   <- signedIn(bob)
        _      <- save(bobs, labelled("one"))
        _      <- after(stops)
        failed <- up(bobs)
        r      <- one(bobs)
      yield assertTrue(failed.status != 200, r.status == Status.Up, r.saved.isEmpty)
    },
    test("stopped before it's down: still up, and nothing waits; stopped just after: its settings are saved") {
      for
        bobs  <- signedIn(bob)
        _     <- save(bobs, labelled("one")) *> up(bobs)
        _     <- before(stops)
        early <- down(bobs)
        still <- one(bobs)
        _     <- after(stops)
        late  <- down(bobs)
        gone  <- one(bobs)
      yield assertTrue(
        early.status != 200,
        still.status == Status.Up,
        still.saved.isEmpty,
        late.status != 200,
        gone.status == Status.Down,
        gone.saved.map(_.settings).contains(labelled("one"))
      )
    },
    test("changed in another tab while it's applied: those changes wait, and began from what was applied") {
      for
        bobs    <- signedIn(bob)
        _       <- save(bobs, labelled("one"))
        r       <- one(bobs)
        _       <- after(bobs.put(path(r), labelled("two").toJson).unit)
        applied <- up(bobs)
        now     <- one(bobs)
        again   <- up(bobs)
        end     <- one(bobs)
      yield assertTrue(
        applied.status == 200,
        now.status == Status.Changed,
        !now.stale,
        now.up.map(_.settings).contains(labelled("one")),
        now.saved.map(_.settings).contains(labelled("two")),
        again.status == 200,
        end.up.map(_.settings).contains(labelled("two"))
      )
    },
    test("a page reads the list while it goes down: its settings aren't lost") {
      for
        bobs   <- signedIn(bob)
        _      <- save(bobs, labelled("one")) *> up(bobs)
        seen   <- Ref.make(Option.empty[Repository])
        _      <- before(one(bobs).flatMap(r => seen.set(Some(r))))
        answer <- down(bobs)
        during <- seen.get
        r      <- one(bobs)
      yield assertTrue(
        answer.status == 200,
        during.exists(d => d.status == Status.Up && d.saved.isEmpty),
        r.status == Status.Down,
        r.saved.map(_.settings).contains(labelled("one"))
      )
    }
  )

  private val sbt = profiles.ProfileSettings(None, Nil, Nil, List("github.com"), Nil, None, false)

  private def profile(b: Browser): Task[profiles.AgentProfile] =
    b.get("/api/agent-profiles")
      .map(_.body.fromJson[List[profiles.AgentProfile]].toOption.flatMap(_.find(_.name == "sbt")))
      .someOrFail(RuntimeException("no sbt"))

  private def saveProfile(b: Browser, s: profiles.ProfileSettings, from: Option[profiles.ProfileSettings] = None) =
    b.post("/api/agent-profiles", profiles.NewAgentProfile("sbt", s, from).toJson)

  private def profileDoes(b: Browser, what: String, body: String = "") = b.post(s"/api/agent-profiles/sbt/$what", body)

  private val wide = sbt.copy(hosts = List("github.com", "api.github.com"))

  private val agentProfiles = List(
    test("stopped half way: applied, the next list drops the row; removed, its settings are saved") {
      for
        alices  <- signedIn(alice)
        _       <- saveProfile(alices, sbt)
        _       <- after(stops)
        applied <- profileDoes(alices, "apply")
        there   <- profile(alices)
        _       <- before(stops)
        early   <- profileDoes(alices, "remove")
        still   <- profile(alices)
        _       <- after(stops)
        late    <- profileDoes(alices, "remove")
        gone    <- profile(alices)
      yield assertTrue(
        List(applied, early, late).forall(_.status != 200),
        List(there, still).forall(p => p.status == profiles.Status.Applied && p.saved.isEmpty),
        gone.status == profiles.Status.Saved,
        gone.saved.map(_.settings).contains(sbt),
        gone.saved.map(_.savedBy).contains("alice")
      )
    },
    test("changed while it's applied, or listed while it's removed: nothing is lost") {
      for
        alices <- signedIn(alice)
        _      <- saveProfile(alices, sbt)
        _      <- after(alices.put("/api/agent-profiles/sbt", wide.toJson).unit)
        _      <- profileDoes(alices, "apply")
        now    <- profile(alices)
        _      <- alices.delete("/api/agent-profiles/sbt")
        _      <- before(profile(alices).unit)
        _      <- profileDoes(alices, "remove")
        gone   <- profile(alices)
      yield assertTrue(
        now.status == profiles.Status.Changed,
        !now.stale,
        now.saved.map(_.settings).contains(wide),
        gone.saved.map(_.settings).contains(sbt)
      )
    },
    test("what is applied changed since the changes began: applied only by someone who saw it") {
      for
        alices <- signedIn(alice)
        _      <- saveProfile(alices, sbt) *> profileDoes(alices, "apply")
        _      <- saveProfile(alices, wide, Some(sbt.copy(triggers = true)))
        stale  <- profile(alices)
        blind  <- profileDoes(alices, "apply")
        seen   <- profileDoes(alices, "apply", stale.applied.map(_.settings).toJson)
        end    <- profile(alices)
      yield assertTrue(
        stale.stale,
        blind.status == 409,
        blind.body.contains("changed since you began"),
        seen.status == 200,
        end.applied.map(_.settings).contains(wide)
      )
    },
    test("an angband-api too old to say what a profile leaves to the cluster: today's defaults aren't copied") {
      for
        alices  <- signedIn(alice)
        _       <- saveProfile(alices, sbt) *> profileDoes(alices, "apply")
        _       <- ZIO.serviceWithZIO[Disturbed](_.old.set(true))
        there   <- profile(alices)
        refused <- profileDoes(alices, "remove")
        after   <- profile(alices)
      yield assertTrue(
        there.applied.exists(!_.exact),
        refused.status == 409,
        refused.body.contains("too old"),
        after.status == profiles.Status.Applied,
        after.saved.isEmpty
      )
    }
  )

  // Each test has its own everything.
  def spec = suite("rows that wait")(
    (repositories ++ agentProfiles).map(
      _.provide(
        FakeAngbandApi.layer(s"${Browser.origin}/login/callback"),
        disturbed,
        RegistrationsInMemory.layer,
        OnboardingsInMemory.layer,
        SavedProfilesInMemory.layer,
        InMemorySessionStore.layer[Session],
        InMemorySessionStore.layer[LoginInProgress],
        SessionServiceLive.layer,
        RegistrationServiceLive.layer,
        OrganizationRequestsInMemory.layer,
        OrganizationRequestServiceLive.layer,
        OnboardingServiceLive.layer,
        AgentProfileServiceLive.layer,
        StartServiceLive.layer,
        app
      )
    )*
  ) @@ TestAspect.withLiveClock @@ TestAspect.withLiveRandom @@ TestAspect.timeout(1.minute)
