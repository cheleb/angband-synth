package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.admin.{
  AnthropicChoice,
  AnthropicNew,
  AnthropicOrganization,
  Federated,
  FederatedChange,
  GitHubCode,
  GitHubInstallation,
  GitHubOrganization,
  GoogleChoice,
  GoogleNew,
  GoogleProject,
  Member,
  MemberChange
}
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.agent as pages
import dev.cheleb.angband.web.agentimage.{AgentImage, AgentImages, NewAgentImage}
import dev.cheleb.angband.web.config.ServerConfig
import dev.cheleb.angband.web.domain.onboarding.OnboardingPort
import dev.cheleb.angband.web.domain.registration.RegistrationPort
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.fake.FakeAngbandApi
import dev.cheleb.angband.web.fake.FakeAngbandApi.{alice, bob, carol, dan, erin}
import dev.cheleb.angband.web.agentprofile as profiles
import dev.cheleb.angband.web.agentprofile.{AgentProfileServiceLive, SavedProfilesInMemory}
import dev.cheleb.angband.web.onboarding.*
import dev.cheleb.angband.web.personal.{Defaults, Personal, SecretValue}
import dev.cheleb.angband.web.organizationrequest.*
import dev.cheleb.angband.web.registration.*
import dev.cheleb.angband.web.run as pageRuns
import dev.cheleb.angband.web.session.*
import zio.*
import zio.http.{Response, Routes}
import zio.json.*
import zio.stream.ZStream
import zio.test.*

import java.time.OffsetDateTime

/**
 * The browser's whole way: our routes, the real client of angband-api, and a
 * stand-in for the API and GitHub.
 */
object HttpApiSpec extends ZIOSpecDefault:

  private type Env = FakeAngbandApi & Routes[Any, Response] & RegistrationPort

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

  private val browser = ZIO.serviceWithZIO[Routes[Any, Response]](Browser.open)
  private val fake    = ZIO.service[FakeAngbandApi]

  private def whoAmI(browser: Browser): Task[Option[Account]] =
    browser.get("/api/session").flatMap(a => read[WhoAmI](a)).map(_.account)

  private def waiting(browser: Browser): Task[List[WaitingPerson]] =
    browser.get("/api/registrations").flatMap(a => read[List[WaitingPerson]](a))

  private def read[A: JsonDecoder](answer: Browser.Answer): Task[A] =
    ZIO.fromEither(answer.body.fromJson[A]).mapError(why => RuntimeException(s"$why in $answer"))

  private val loggingIn = suite("logging in")(
    test("nobody is signed in at first") {
      browser.flatMap(whoAmI).map(account => assertTrue(account.isEmpty))
    },
    test("a user comes back signed in, and the browser never gets their token") {
      for
        api     <- fake
        bobs    <- browser
        back    <- bobs.logIn(api, bob)
        account <- whoAmI(bobs)
        session <- bobs.get("/api/session")
        kept    <- bobs.cookies
      yield assertTrue(
        back.status == 302,
        back.location.contains("/"),
        back.body.isEmpty,
        account.contains(Account("bob", Standing.User)),
        !session.body.contains("token"),
        kept.keySet == Set(Cookies.session)
      )
    },
    test("the cookies: no script reads them, and no other site sends the session's") {
      for
        api   <- fake
        bobs  <- browser
        start <- bobs.post("/api/login", "{}")
        back  <- bobs.logIn(api, bob)
        all    = start.cookies ++ back.cookies
      yield assertTrue(
        all.forall(c =>
          c.startsWith("__Host-") && c.toLowerCase.contains("; httponly") && c.contains("; Secure") && c.contains(
            "; Path=/;"
          )
        ),
        start.cookies.forall(_.contains("SameSite=Lax")),
        back.cookies.filter(_.startsWith(Cookies.session)).forall(_.contains("SameSite=Strict"))
      )
    },
    test("an admin is told they are one") {
      for
        api     <- fake
        alices  <- browser
        _       <- alices.logIn(api, alice)
        account <- whoAmI(alices)
      yield assertTrue(account.contains(Account("alice", Standing.User, admin = true)))
    },
    test("a suspended one is told so, without a session") {
      for
        api    <- fake
        carols <- browser
        back   <- carols.logIn(api, carol)
        kept   <- carols.cookies
      yield assertTrue(back.location.contains("/?failed=suspended"), kept.isEmpty)
    },
    test("another browser's login, another state, or the same answer twice: no session") {
      for
        api                <- fake
        (bobs, attackers)  <- browser <*> browser
        (state, challenge) <- attackers.start()
        address            <- api.approve(bob, state, challenge)
        without            <- bobs.back(address) // no login of its own
        _                  <- bobs.start()
        others             <- bobs.back(address) // a login, with another state
        _                  <- attackers.back(address)
        again              <- attackers.back(address)
        kept               <- bobs.cookies
      yield assertTrue(
        List(without, others, again).forall(_.location.contains("/?failed=expired")),
        kept.isEmpty
      )
    },
    test("refused on GitHub") {
      for
        bobs       <- browser
        (state, _) <- bobs.start()
        back       <- bobs.get(s"/login/callback?error=access_denied&state=$state")
      yield assertTrue(back.location.contains("/?failed=refused"))
    },
    test("signing out ends the session, not only the cookie") {
      for
        api    <- fake
        bobs   <- browser
        _      <- bobs.logIn(api, bob)
        key    <- bobs.cookies.map(_(Cookies.session))
        out    <- bobs.post("/api/logout")
        kept   <- bobs.cookies
        stolen <- bobs.get("/api/session") // the jar is empty: below, the old cookie itself
        routes <- ZIO.service[Routes[Any, Response]]
        old    <- ZIO.scoped(
                 routes.runZIO(
                   zio.http.Request
                     .get(zio.http.URL.root / "api" / "session")
                     .addHeader("Cookie", s"${Cookies.session}=$key")
                 )
               ) // what a thief would do
        body <- old.body.asString
      yield assertTrue(out.status == 200, kept.isEmpty, stolen.body == "{}", body == "{}")
    },
    test("suspended while signed in: the session ends, and the next login says why") {
      for
        api    <- fake
        bobs   <- browser
        _      <- bobs.logIn(api, bob)
        before <- whoAmI(bobs)
        _      <- api.setState(FakeAngbandApi.idOf(bob.githubId), UserState.suspended)
        after  <- whoAmI(bobs)
        back   <- bobs.logIn(api, bob)
      yield assertTrue(before.nonEmpty, after.isEmpty, back.location.contains("/?failed=suspended"))
    },
    test("removed while signed in: the session ends") {
      for
        api    <- fake
        bobs   <- browser
        _      <- bobs.logIn(api, bob)
        before <- whoAmI(bobs)
        _      <- api.remove(bob.githubId)
        after  <- whoAmI(bobs)
      yield assertTrue(before.nonEmpty, after.isEmpty)
    },
    test("angband-api is down: said so, and the session stays") {
      for
        api    <- fake
        bobs   <- browser
        _      <- bobs.logIn(api, bob)
        _      <- api.down(true)
        answer <- bobs.get("/api/session")
        _      <- api.down(false)
        back   <- whoAmI(bobs)
      yield assertTrue(answer.status == 503, back.nonEmpty)
    }
  )

  private val joining = suite("asking to join")(
    test("asks, waits, is approved by an admin, and logs in as a user") {
      for
        api            <- fake
        (dans, alices) <- browser <*> browser
        back           <- dans.logIn(api, dan, joining = Some(" hello "))
        asked          <- whoAmI(dans)
        before         <- api.users
        _              <- alices.logIn(api, alice)
        list           <- waiting(alices)
        approved       <- alices.post(s"/api/registrations/${dan.githubId}/approve")
        after          <- api.users
        told           <- whoAmI(dans)
        _              <- dans.logIn(api, dan)
        in             <- whoAmI(dans)
        left           <- waiting(alices)
      yield assertTrue(
        back.location.contains("/register"),
        asked.map(_.standing).contains(Standing.Waiting),
        !before.exists(_.github == "dan"),
        list.map(w => (w.github, w.message)) == List(("dan", Some("hello"))),
        approved.status == 200,
        after.exists(u => u.github == "dan" && u.state == UserState.active),
        told.map(_.standing).contains(Standing.Approved),
        in.contains(Account("dan", Standing.User)),
        left.isEmpty
      )
    },
    test("logging in first, then asking") {
      for
        api   <- fake
        dans  <- browser
        _     <- dans.logIn(api, dan)
        known <- whoAmI(dans)
        asked <- dans.post("/api/registration", """{"message":"hi"}""").flatMap(a => read[Account](a))
      yield assertTrue(known.contains(Account("dan", Standing.Stranger)), asked.standing == Standing.Waiting)
    },
    test("a refused one is told why, and asking again changes nothing") {
      for
        api            <- fake
        (dans, alices) <- browser <*> browser
        _              <- dans.logIn(api, dan, joining = Some("hello"))
        _              <- alices.logIn(api, alice)
        refused        <- alices.post(s"/api/registrations/${dan.githubId}/refuse", """{"reason":"who are you?"}""")
        _              <- dans.logIn(api, dan, joining = Some("please"))
        told           <- whoAmI(dans)
        late           <- alices.post(s"/api/registrations/${dan.githubId}/approve")
        users          <- api.users
      yield assertTrue(
        refused.status == 200,
        told.map(a => (a.standing, a.reason)).contains((Standing.Refused, Some("who are you?"))),
        late.status == 409,
        !users.exists(_.github == "dan")
      )
    },
    test("nobody but an admin sees who waits, or answers them") {
      for
        api                  <- fake
        (dans, bobs, nobody) <- browser <*> browser <*> browser
        _                    <- dans.logIn(api, dan, joining = Some("hello"))
        _                    <- bobs.logIn(api, bob)
        calls                 = (b: Browser) =>
                  ZIO.collectAll(
                    List(
                      b.get("/api/registrations"),
                      b.post(s"/api/registrations/${dan.githubId}/approve"),
                      b.post(s"/api/registrations/${dan.githubId}/refuse", "{}")
                    )
                  )
        answers <- ZIO.foreach(List(dans, bobs, nobody))(calls)
        users   <- api.users
        told    <- whoAmI(dans)
      yield assertTrue(
        answers.map(_.map(_.status)) == List(List(403, 403, 403), List(403, 403, 403), List(401, 401, 401)),
        !answers.flatten.exists(_.body.contains("hello")),
        !users.exists(_.github == "dan"),
        told.map(_.standing).contains(Standing.Waiting)
      )
    },
    test("an approval that stopped half way: refusing is refused, approving again finishes") {
      for
        api            <- fake
        (dans, alices) <- browser <*> browser
        _              <- dans.logIn(api, dan, joining = Some("hello"))
        _              <- alices.logIn(api, alice)
        _              <- api.add(dan) // the API's part is done, the database's isn't
        refused        <- alices.post(s"/api/registrations/${dan.githubId}/refuse", "{}")
        again          <- alices.post(s"/api/registrations/${dan.githubId}/approve")
        left           <- waiting(alices)
      yield assertTrue(refused.status == 409, again.status == 200, left.isEmpty)
    },
    test("a handle that has changed hands isn't approved") {
      for
        api    <- fake
        alices <- browser
        _      <- alices.logIn(api, alice)
        now    <- Clock.currentDateTime
        _      <- ZIO.serviceWithZIO[RegistrationPort](
               _.ask(RegistrationPortContract.registration(666).copy(github = erin.github, requestedAt = now))
             )
        answer <- alices.post("/api/registrations/666/approve")
        left   <- waiting(alices)
      yield assertTrue(answer.status == 409, left.map(_.githubId) == List(666L))
    },
    test("a message has a limit") {
      for
        api     <- fake
        dans    <- browser
        _       <- dans.logIn(api, dan)
        tooLong <- dans.post("/api/registration", s"""{"message":"${"x" * 501}"}""")
        atLogin <- dans.post("/api/login", s"""{"joining":{"message":"${"x" * 501}"}}""")
      yield assertTrue(tooLong.status == 400, atLogin.status == 400)
    }
  )

  private val guards = suite("guards")(
    test("a request of another site, or of none, changes nothing") {
      for
        api     <- fake
        bobs    <- browser
        _       <- bobs.logIn(api, bob)
        foreign <- ZIO.foreach(List(Some("https://evil.test"), Some("null"), Some("http://web.test"), None))(origin =>
                     bobs.post("/api/logout", origin = origin)
                   )
        still <- whoAmI(bobs)
      yield assertTrue(foreign.forall(_.status == 403), still.nonEmpty)
    },
    test("the answers' headers") {
      for
        bobs    <- browser
        answers <- ZIO.foreach(List("/", "/register", "/api/session", "/login/callback", "/nope"))(bobs.get)
        api      = answers.slice(2, 4)
      yield assertTrue(
        answers.forall(_.headers.get("x-content-type-options").contains("nosniff")),
        answers.take(4).forall(_.headers.get("content-security-policy").exists(_.contains("default-src 'self'"))),
        api.forall(_.headers.get("cache-control").contains("no-store"))
      )
    }
  )

  private val orca = FakeAngbandApi.agentOf("orca", "angband/orca")

  private def request(path: String, at: OffsetDateTime) =
    Decision(at, "allow", "GET", "github.com", path, secrets = Some(List("GITHUB_TOKEN")))

  /**
   * The stream's decisions, without its pings.
   */
  private def decisionsOf(events: ZStream[Any, Throwable, String]): ZStream[Any, Throwable, (String, pages.Decision)] =
    events
      .filter(_.contains("event: decision"))
      .mapZIO { event =>
        val field =
          (name: String) => event.linesIterator.find(_.startsWith(s"$name: ")).fold("")(_.drop(name.length + 2))
        ZIO.fromEither(field("data").fromJson[pages.Decision]).mapBoth(RuntimeException(_), field("id") -> _)
      }

  private val agents = suite("agents")(
    test("everyone sees their own, and nobody else's") {
      for
        api    <- fake
        _      <- api.agents(alice, orca)
        alices <- browser
        bobs   <- browser
        dans   <- browser
        _      <- alices.logIn(api, alice)
        _      <- bobs.logIn(api, bob)
        _      <- dans.logIn(api, dan)
        hers   <- alices.get("/api/agents").flatMap(a => read[List[pages.Agent]](a))
        one    <- alices.get("/api/agents/orca").flatMap(a => read[pages.Agent](a))
        his    <- bobs.get("/api/agents")
        peek   <- bobs.get("/api/agents/orca")
        spy    <- bobs.get("/api/agents/orca/decisions")
        dan    <- dans.get("/api/agents")
        nobody <- browser.flatMap(_.get("/api/agents"))
      yield assertTrue(
        hers.map(a => (a.name, a.repository, a.state, a.harness)) == List(
          ("orca", "angband/orca", "ready", Some("claude"))
        ),
        one == hers.head,
        his.body == "[]",
        peek.status == 404,
        spy.status == 404,
        dan.status == 403,
        nobody.status == 401
      )
    },
    test("a name that isn't one goes no further") {
      for
        api     <- fake
        alices  <- browser
        _       <- alices.logIn(api, alice)
        answers <-
          ZIO.foreach(List("%2e%2e", "Orca", "a%2Fb", "x" * 51))(name => alices.get(s"/api/agents/$name/decisions"))
      yield assertTrue(answers.forall(a => Set(400, 404)(a.status)))
    },
    test("decisions: the last ones, then each new one") {
      ZIO.scoped {
        for
          api    <- fake
          now    <- Clock.currentDateTime
          _      <- api.agents(alice, orca)
          _      <- api.decide(alice, "orca", request("/before", now.minusMinutes(1)))
          _      <- api.decide(alice, "orca", request("/long-ago", now.minusHours(1)))
          _      <- api.decide(alice, "another", request("/another", now))
          alices <- browser
          _      <- alices.logIn(api, alice)
          seen   <- Queue.unbounded[(String, pages.Decision)]
          events <- alices.follow("/api/agents/orca/decisions")
          _      <- decisionsOf(events).runForeach(seen.offer).forkScoped
          first  <- seen.take
          _      <- api.decide(
                 alice,
                 "orca",
                 Decision(now, "deny", "GET", "example.com", "/", reason = Some("no"), leak = Some(true))
               )
          second <- seen.take
        yield assertTrue(
          first._2.path == "/before",
          first._2.secrets.contains(List("GITHUB_TOKEN")),
          second._2.host == "example.com",
          second._2.denied,
          second._2.leaked,
          second._1 == now.toString
        )
      }
    },
    test("opened again, the stream goes on from the last one seen") {
      ZIO.scoped {
        for
          api    <- fake
          now    <- Clock.currentDateTime
          _      <- api.agents(alice, orca)
          _      <- ZIO.foreachDiscard(1 to 3)(n => api.decide(alice, "orca", request(s"/$n", now.minusMinutes(5L - n))))
          alices <- browser
          _      <- alices.logIn(api, alice)
          all    <- alices.follow("/api/agents/orca/decisions").flatMap(e => decisionsOf(e).take(3).runCollect)
          again  <- alices
                     .follow("/api/agents/orca/decisions", Some(all(1)._1))
                     .flatMap(e => decisionsOf(e).take(2).runCollect)
        yield assertTrue(all.map(_._2.path) == Chunk("/1", "/2", "/3"), again.map(_._2.path) == Chunk("/2", "/3"))
      }
    },
    test("the page is closed: so is our connection to angband-api") {
      for
        api    <- fake
        _      <- api.agents(alice, orca)
        alices <- browser
        _      <- alices.logIn(api, alice)
        before <- api.followers.delay(50.millis).repeatUntil(_ == 0)
        during <- ZIO.scoped {
                    for
                      events <- alices.follow("/api/agents/orca/decisions")
                      _      <- events.runDrain.forkScoped
                      one    <- api.followers.repeatUntil(_ == 1)
                    yield one
                  }
        _ <- api.followers.delay(50.millis).repeatUntil(_ == 0)
      yield assertTrue(before == 0, during == 1)
    },
    test("even when it's closed while we're still connecting") {
      for
        api    <- fake
        _      <- api.agents(alice, orca)
        alices <- browser
        _      <- alices.logIn(api, alice)
        _      <- ZIO.foreachParDiscard(1 to 20)(n =>
               ZIO.scoped(
                 alices.follow("/api/agents/orca/decisions").flatMap(_.runDrain.forkScoped) *> ZIO.sleep((n * 2).millis)
               )
             )
        // Those that were connecting have had the time to.
        _ <- api.followers.delay(50.millis).repeatUntil(_ == 0).delay(1.second)
      yield assertCompletes
    },
    test("signed out, what was open ends") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.agents(alice, orca)
          alices <- browser
          _      <- alices.logIn(api, alice)
          events <- alices.follow("/api/agents/orca/decisions")
          end    <- events.runDrain.forkScoped
          _      <- api.followers.repeatUntil(_ == 1)
          _      <- alices.post("/api/logout")
          _      <- end.join
          _      <- api.followers.delay(50.millis).repeatUntil(_ == 0)
        yield assertCompletes
      }
    },
    test("angband-api doesn't answer: the page is told, before any stream") {
      for
        api     <- fake
        _       <- api.agents(alice, orca)
        alices  <- browser
        _       <- alices.logIn(api, alice)
        _       <- api.down(true)
        answers <- ZIO.foreach(List("/api/agents", "/api/agents/orca", "/api/agents/orca/decisions"))(alices.get)
        _       <- api.down(false)
      yield assertTrue(answers.forall(_.status == 503))
    }
  ) @@ TestAspect.sequential @@ TestAspect.timeout(30.seconds)

  private def wanted(repository: String = "angband/orca", name: String = "orca") =
    (s"/api/agents/$name/start", pages.NewAgent(repository, Some("orca"), 3600, Map("anthropic" -> "personal")).toJson)

  private def startsOf(events: ZStream[Any, Throwable, String]): ZStream[Any, Throwable, Option[pages.Start]] =
    events
      .filter(_.contains("event: start"))
      .mapZIO(event =>
        ZIO
          .fromEither(
            event.linesIterator.find(_.startsWith("data: ")).fold("")(_.drop(6)).fromJson[Option[pages.Start]]
          )
          .mapError(RuntimeException(_))
      )

  /**
   * What a page opened now sees, until it's enough.
   */
  private def startUntil(browser: Browser, name: String = "orca")(enough: Option[pages.Start] => Boolean) =
    ZIO.scoped(
      browser.follow(s"/api/agents/$name/start").flatMap(e => startsOf(e).filter(enough).runHead.map(_.flatten))
    )

  private def startingAs(who: FakeAngbandApi.Account) =
    for
      api  <- fake
      _    <- api.agents(alice) *> api.agents(bob) *> api.holdStarts(false) *> api.down(false)
      page <- browser
      _    <- page.logIn(api, who)
    yield (api, page)

  private val ended = (s: Option[pages.Start]) => s.exists(_.end.isDefined)

  private val starting = suite("starting and stopping agents")(
    test("what can be chosen, with their own default first in mind") {
      for
        (api, alices) <- startingAs(alice)
        bobs          <- browser
        _             <- bobs.logIn(api, bob)
        hers          <- alices.get("/api/agent-choices").flatMap(a => read[pages.StartChoices](a))
        his           <- bobs.get("/api/agent-choices").flatMap(a => read[pages.StartChoices](a))
        nobody        <- browser.flatMap(_.get("/api/agent-choices"))
      yield assertTrue(
        hers.defaultProfile == "repo-rw",
        hers.profiles.map(_.name) == List("orca", "repo-rw"),
        hers.providers.map(p => (p.name, p.chosen)) == List(("anthropic", "personal"), ("other", "personal")),
        hers.providersOf("orca").map(_.name) == List("anthropic"),
        hers.providersOf("orca").flatMap(_.choices).filter(_.personal).map(_.name) == List("personal"),
        his.providersOf("orca").map(_.chosen) == List("federated"),
        nobody.status == 401
      )
    },
    test("it goes on without the page, which finds its steps again") {
      for
        (api, alices) <- startingAs(alice)
        _             <- api.holdStarts(true)
        nothing       <- startUntil(alices)(_ => true)
        (path, body)   = wanted()
        begun         <- alices.post(path, body)
        first         <- startUntil(alices)(_.exists(_.steps.nonEmpty))
        // No page is open now.
        going <- api.followers.delay(300.millis)
        twice <- alices.post(path, body)
        _     <- api.holdStarts(false)
        last  <- startUntil(alices)(ended)
        agent <- alices.get("/api/agents/orca").flatMap(a => read[pages.Agent](a))
        again <- alices.post(path, body)
        _     <- startUntil(alices)(ended)
      yield assertTrue(
        nothing.isEmpty,
        begun.status == 200,
        first.exists(_.end.isEmpty),
        going == 1,
        twice.status == 409,
        twice.body.contains("starting already"),
        last.exists(s => s.steps.size == 4 && s.end.contains(pages.StartEnd())),
        agent.state == "ready",
        again.status == 200
      )
    },
    test("a name taken by another repository: refused before anything starts, in words") {
      for
        (api, alices) <- startingAs(alice)
        _             <- api.agents(alice, orca)
        (path, body)   = wanted("angband/silmaril")
        taken         <- alices.post(path, body)
        start         <- startUntil(alices)(_ => true)
        (_, sameOne)   = wanted("Angband/Orca")
        _             <- alices.post(path, sameOne)
        resumed       <- startUntil(alices)(ended)
      yield assertTrue(
        resumed.exists(s => s.wanted.repository == "angband/orca" && s.end.contains(pages.StartEnd())),
        taken.status == 409,
        taken.body.contains("works on angband/orca already: give this one another name"),
        start.isEmpty
      )
    },
    test("refused on the way: the steps, and why it stopped") {
      for
        (_, alices) <- startingAs(alice)
        (path, body) = wanted("angband/refused", "refused")
        _           <- alices.post(path, body)
        last        <- startUntil(alices, "refused")(ended)
      yield assertTrue(
        last.exists(_.steps.size == 1),
        last.flatMap(_.end).flatMap(_.problem).exists(_.contains("not accepted"))
      )
    },
    test("in an organization not granted: refused before anything starts, though the check wasn't asked") {
      for
        (_, alices) <- startingAs(alice)
        (path, body) = wanted("org-b/tools", "ungranted")
        _           <- alices.post(path, body)
        last        <- startUntil(alices, "ungranted")(ended)
      yield assertTrue(
        last.exists(_.steps.isEmpty),
        last.flatMap(_.end).flatMap(_.problem).exists(_.contains("an admin hasn't granted you org-b"))
      )
    },
    test("what can't be right isn't asked") {
      for
        (_, alices) <- startingAs(alice)
        answers     <- ZIO.foreach(List(wanted("orca"), wanted(name = "Orca"), wanted("angband/orca/x")))(alices.post(_, _))
      yield assertTrue(answers.forall(a => Set(400, 404)(a.status)))
    },
    test("extended, then stopped: asked about its workspace, each time") {
      for
        (api, alices) <- startingAs(alice)
        (path, body)   = wanted()
        _             <- alices.post(path, body) *> startUntil(alices)(ended)
        now           <- Clock.currentDateTime
        until         <- alices
                   .post("/api/agents/orca/extend", pages.Extension(86400).toJson)
                   .flatMap(a => read[pages.Expiry](a))
        agent    <- alices.get("/api/agents/orca").flatMap(a => read[pages.Agent](a))
        unsaid   <- alices.delete("/api/agents/orca")
        still    <- alices.get("/api/agents/orca")
        keeping  <- alices.delete("/api/agents/orca?keepWorkspace=true")
        kept     <- api.keptWorkspaces
        gone     <- alices.get("/api/agents/orca")
        nothing  <- startUntil(alices)(_ => true)
        _        <- alices.post(path, body) *> startUntil(alices)(ended)
        deleting <- alices.delete("/api/agents/orca?keepWorkspace=false")
        none     <- api.keptWorkspaces
      yield assertTrue(
        until.expiresAt.isAfter(now.plusHours(23)),
        agent.grant.expiresAt.map(_.toInstant).contains(until.expiresAt.toInstant),
        unsaid.status == 400,
        still.status == 200,
        keeping.status == 200,
        kept == Set("orca"),
        gone.status == 404,
        nothing.isEmpty,
        deleting.status == 200,
        none.isEmpty
      )
    },
    test("stopped while it starts: the start ends too") {
      for
        (api, alices) <- startingAs(alice)
        _             <- api.holdStarts(true)
        (path, body)   = wanted()
        _             <- alices.post(path, body) *> startUntil(alices)(_.exists(_.steps.nonEmpty))
        stopped       <- alices.delete("/api/agents/orca?keepWorkspace=false")
        _             <- api.followers.delay(50.millis).repeatUntil(_ == 0)
        start         <- startUntil(alices)(_ => true)
        _             <- api.holdStarts(false)
      yield assertTrue(stopped.status == 200, start.isEmpty)
    },
    test("nobody else's: not to see, extend nor stop") {
      for
        (api, alices) <- startingAs(alice)
        (path, body)   = wanted()
        _             <- alices.post(path, body) *> startUntil(alices)(ended)
        bobs          <- browser
        _             <- bobs.logIn(api, bob)
        seen          <- startUntil(bobs)(_ => true)
        extended      <- bobs.post("/api/agents/orca/extend", pages.Extension(86400).toJson)
        stopped       <- bobs.delete("/api/agents/orca?keepWorkspace=false")
        stranger      <- browser
        nobody        <- ZIO.foreach(List(path, "/api/agents/orca/extend"))(stranger.post(_, body))
        still         <- alices.get("/api/agents/orca")
      yield assertTrue(
        seen.isEmpty,
        extended.status == 404,
        stopped.status == 404,
        nobody.forall(_.status == 401),
        still.status == 200
      )
    },
    test("angband-api doesn't answer: the form is told, and nothing starts") {
      for
        (api, alices) <- startingAs(alice)
        (path, body)   = wanted()
        _             <- api.down(true)
        answer        <- alices.post(path, body)
        choices       <- alices.get("/api/agent-choices")
        _             <- api.down(false)
        start         <- startUntil(alices)(_ => true)
      yield assertTrue(answer.status == 503, choices.status == 503, start.isEmpty)
    }
  ) @@ TestAspect.sequential @@ TestAspect.timeout(60.seconds)

  private val aRun = Run(
    "orca-x7k2p",
    "angband/orca",
    "running",
    trigger = Some(RunTrigger("angband:implement", 42)),
    harness = Some("claude")
  )

  /**
   * An output as a page ends up with it, and its end.
   */
  private def outputOf(events: ZStream[Any, Throwable, String]): Task[(String, Option[pageRuns.OutputEnd])] =
    val data = (event: String) => event.linesIterator.find(_.startsWith("data: ")).fold("")(_.drop(6))
    events.runFold(("", Option.empty[pageRuns.OutputEnd])) { case ((text, end), event) =>
      if event.contains("event: output") then (text + data(event).fromJson[String].getOrElse("?"), end)
      else if event.contains("event: end") then (text, data(event).fromJson[pageRuns.OutputEnd].toOption)
      else (text, end)
    }

  private val runs = suite("runs")(
    test("everyone sees their own, and nobody else's") {
      for
        api    <- fake
        _      <- api.runs(alice, aRun)
        alices <- browser
        bobs   <- browser
        _      <- alices.logIn(api, alice)
        _      <- bobs.logIn(api, bob)
        hers   <- alices.get("/api/runs").flatMap(a => read[List[pageRuns.Run]](a))
        one    <- alices.get("/api/runs/orca-x7k2p").flatMap(a => read[pageRuns.Run](a))
        his    <- bobs.get("/api/runs")
        peek   <- ZIO.foreach(List("", "/output"))(p => bobs.get(s"/api/runs/orca-x7k2p$p"))
        nobody <-
          browser.flatMap(b => ZIO.foreach(List("", "/orca-x7k2p", "/orca-x7k2p/output"))(p => b.get(s"/api/runs$p")))
      yield assertTrue(
        hers == List(one),
        one.trigger.map(_.issue).contains(42),
        one.harness.contains("claude"),
        his.body == "[]",
        peek.forall(_.status == 404),
        nobody.forall(_.status == 401)
      )
    },
    test("the organization's are for admins, apart from their own") {
      ZIO.scoped {
        for
          api     <- fake
          _       <- api.runs(alice, aRun)
          _       <- api.organizationRuns(aRun.copy(name = "palantir-58c2k", state = "succeeded"))
          _       <- api.write("palantir-58c2k", "done\n")
          alices  <- browser
          bobs    <- browser
          _       <- alices.logIn(api, alice)
          _       <- bobs.logIn(api, bob)
          own     <- alices.get("/api/runs").flatMap(a => read[List[pageRuns.Run]](a))
          all     <- alices.get("/api/organization-runs").flatMap(a => read[List[pageRuns.Run]](a))
          output  <- alices.follow("/api/organization-runs/palantir-58c2k/output").flatMap(outputOf)
          crossed <- ZIO.foreach(List("/api/runs/palantir-58c2k", "/api/organization-runs/orca-x7k2p"))(alices.get)
          paths    = List("", "/palantir-58c2k", "/palantir-58c2k/output").map(p => s"/api/organization-runs$p")
          his     <- ZIO.foreach(paths)(bobs.get)
          nobody  <- browser.flatMap(b => ZIO.foreach(paths)(b.get))
        yield assertTrue(
          own.map(_.name) == List("orca-x7k2p"),
          all.map(_.name) == List("palantir-58c2k"),
          output == ("done\n", Some(pageRuns.OutputEnd())),
          crossed.forall(_.status == 404),
          his.forall(_.status == 403),
          nobody.forall(_.status == 401)
        )
      }
    },
    test("stopped by its owner, and by nobody else; never the organization's") {
      for
        api    <- fake
        _      <- api.runs(alice, aRun) *> api.organizationRuns(aRun.copy(name = "palantir-58c2k"))
        alices <- browser
        bobs   <- browser
        _      <- alices.logIn(api, alice)
        _      <- bobs.logIn(api, bob)
        his    <- bobs.delete("/api/runs/orca-x7k2p")
        theirs <- ZIO.foreach(List("/api/runs/palantir-58c2k", "/api/organization-runs/palantir-58c2k"))(alices.delete)
        hers   <- alices.delete("/api/runs/orca-x7k2p")
        left   <- alices.get("/api/runs")
      yield assertTrue(
        his.status == 404,
        theirs.forall(a => Set(404, 405)(a.status)),
        hers.status == 200,
        left.body == "[]"
      )
    },
    test("its output: what it wrote, what it writes, and its end") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.runs(alice, aRun.copy(name = "orca-live1"))
          _      <- api.write("orca-live1", "one\n\n  two é\r\n")
          alices <- browser
          _      <- alices.logIn(api, alice)
          all    <- alices.follow("/api/runs/orca-live1/output").flatMap(outputOf(_).forkScoped)
          _      <- api.followers.repeatUntil(_ == 1)
          _      <- api.write("orca-live1", "data: three")
          _      <- api.setRun("orca-live1", "succeeded", Some(0))
          read   <- all.join
        yield assertTrue(read == ("one\n\n  two é\r\ndata: three", Some(pageRuns.OutputEnd())))
      }
    },
    test("a run that writes nothing for a while is still followed") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.runs(alice, aRun.copy(name = "orca-quiet"))
          alices <- browser
          _      <- alices.logIn(api, alice)
          events <- alices.follow("/api/runs/orca-quiet/output")
          all    <- outputOf(events).forkScoped
          _      <- (api.write("orca-quiet", "done\n") *> api.setRun("orca-quiet", "succeeded", Some(0))).delay(1.second)
          read   <- all.join
        yield assertTrue(read == ("done\n", Some(pageRuns.OutputEnd())))
      }
    },
    test("cut while it runs: no end, so the page opens it again, from the start") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.runs(alice, aRun.copy(name = "orca-cut1"))
          _      <- api.write("orca-cut1", "one\n")
          alices <- browser
          _      <- alices.logIn(api, alice)
          cut    <- alices.follow("/api/runs/orca-cut1/output").flatMap(outputOf(_).forkScoped)
          _      <- api.followers.repeatUntil(_ == 1)
          _      <- api.cutOutputs
          before <- cut.join
          _      <- api.write("orca-cut1", "two\n") *> api.setRun("orca-cut1", "failed", Some(1))
          after  <- alices.follow("/api/runs/orca-cut1/output").flatMap(outputOf)
        yield assertTrue(before == ("one\n", None), after == ("one\ntwo\n", Some(pageRuns.OutputEnd())))
      }
    },
    test("its state says it is over a moment after its output does") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.runs(alice, aRun.copy(name = "orca-lag"))
          _      <- api.write("orca-lag", "one\n")
          alices <- browser
          _      <- alices.logIn(api, alice)
          all    <- alices.follow("/api/runs/orca-lag/output").flatMap(outputOf(_).forkScoped)
          _      <- api.followers.repeatUntil(_ == 1)
          _      <- api.cutOutputs
          _      <- api.setRun("orca-lag", "succeeded", Some(0)).delay(1.second)
          read   <- all.join
        yield assertTrue(read == ("one\n", Some(pageRuns.OutputEnd())))
      }
    },
    test("an old run whose output is gone: the page is told, once") {
      ZIO.scoped {
        for
          api    <- fake
          _      <- api.runs(alice, aRun.copy(name = "orca-old", state = "failed", reason = Some(FakeAngbandApi.gone)))
          alices <- browser
          _      <- alices.logIn(api, alice)
          read   <- alices.follow("/api/runs/orca-old/output").flatMap(outputOf)
        yield assertTrue(read._1 == "", read._2.exists(_.problem.nonEmpty))
      }
    },
    test("the page is closed: so is our connection to angband-api") {
      for
        api    <- fake
        _      <- api.runs(alice, aRun.copy(name = "orca-left"))
        _      <- api.write("orca-left", "one\n")
        alices <- browser
        _      <- alices.logIn(api, alice)
        _      <- api.followers.delay(50.millis).repeatUntil(_ == 0)
        _      <- ZIO.scoped {
               alices.follow("/api/runs/orca-left/output").flatMap(_.runDrain.forkScoped) *>
                 api.followers.repeatUntil(_ == 1)
             }
        _ <- api.followers.delay(50.millis).repeatUntil(_ == 0)
      yield assertCompletes
    }
  ) @@ TestAspect.sequential @@ TestAspect.timeout(30.seconds)

  // One after the other: the agents' and the runs' count who is following.
  private val implement =
    Trigger("angband:implement", List("orca", "run", "{{.Task}}"), Some("orca"), RunAs.labeller)
  private val settings = Settings(None, List(implement))

  private def repositories(browser: Browser): Task[List[Repository]] =
    browser.get("/api/repositories").flatMap(a => read[List[Repository]](a))

  private def save(browser: Browser, name: String, wanted: Settings = settings): Task[Browser.Answer] =
    browser.post("/api/repositories", NewRepository(name, wanted).toJson)

  /**
   * As the page shows it, with the path of what it can do.
   */
  private def one(browser: Browser, name: String): Task[(Repository, String)] =
    repositories(browser)
      .map(_.find(_.repository == name))
      .someOrFail(RuntimeException(s"no $name"))
      .map(r => (r, r.saved.fold("")(s => s"/api/repositories/${s.id}")))

  /**
   * By its name: once up, nothing may be saved for it.
   */
  private def putDown(browser: Browser, name: String): Task[Browser.Answer] =
    browser.post("/api/repositories/down", LiveRepository(name).toJson)

  private def signedIn(who: FakeAngbandApi.Account) =
    for
      api <- fake
      b   <- browser
      _   <- b.logIn(api, who)
    yield b

  private val onboarding = suite("repositories")(
    test("saved, up, changed, applied, down, forgotten: a row is what waits") {
      for
        api        <- fake
        bobs       <- signedIn(bob)
        added      <- save(bobs, "angband/journey")
        (r, path)  <- one(bobs, "angband/journey")
        before     <- api.repositories
        up         <- bobs.post(s"$path/up")
        (there, _) <- one(bobs, "angband/journey")
        applyGone  <- bobs.post(s"$path/up")
        other       = settings.copy(triggers = List(implement.copy(label = "angband:other")))
        changed    <- bobs.post("/api/repositories", NewRepository("angband/journey", other, Some(settings)).toJson)
        (still, p) <- one(bobs, "angband/journey")
        applied    <- bobs.post(s"$p/up")
        (after, _) <- one(bobs, "angband/journey")
        down       <- putDown(bobs, "angband/journey")
        again      <- putDown(bobs, "angband/journey")
        (kept, k)  <- one(bobs, "angband/journey")
        left       <- api.repositories
        forgotten  <- bobs.delete(k)
        none       <- repositories(bobs)
      yield assertTrue(
        List(added, up, changed, applied, down, again, forgotten).forall(_.status == 200),
        r.status == Status.Down,
        r.mine,
        !before.exists(_.repository == "angband/journey"),
        there.status == Status.Up,
        there.mine,
        there.saved.isEmpty,
        there.up.flatMap(_.declaredBy).contains("bob"),
        applyGone.status == 404,
        still.status == Status.Changed,
        !still.stale,
        still.up.map(_.settings).contains(settings),
        after.status == Status.Up,
        after.saved.isEmpty,
        after.up.map(_.settings).contains(other),
        kept.status == Status.Down,
        kept.saved.map(_.settings).contains(other),
        !left.exists(_.repository == "angband/journey"),
        !none.exists(_.repository == "angband/journey")
      )
    },
    test("changes that wait: discarded, what is up stays; put down, they are what is kept") {
      for
        api       <- fake
        bobs      <- signedIn(bob)
        _         <- api.declare(Some(bob), "angband/waits", RepositoryTrigger("a", List("b"), Some("orca"), Some("labeller")))
        (u, _)    <- one(bobs, "angband/waits")
        live       = u.up.map(_.settings)
        _         <- bobs.post("/api/repositories", NewRepository("angband/waits", settings, live).toJson)
        (_, path) <- one(bobs, "angband/waits")
        discarded <- bobs.delete(path)
        (back, _) <- one(bobs, "angband/waits")
        _         <- bobs.post("/api/repositories", NewRepository("angband/waits", settings, live).toJson)
        down      <- putDown(bobs, "angband/waits")
        (kept, _) <- one(bobs, "angband/waits")
      yield assertTrue(
        discarded.status == 200,
        back.status == Status.Up,
        back.up.map(_.settings) == live,
        down.status == 200,
        kept.status == Status.Down,
        kept.saved.map(_.settings).contains(settings)
      )
    },
    test("what runs changed since the changes began: said so, and applied only by someone who saw it") {
      for
        api     <- fake
        bobs    <- signedIn(bob)
        name     = "angband/stale"
        declared = (label: String) =>
                     api.declare(Some(bob), name, RepositoryTrigger(label, List("b"), Some("orca"), Some("labeller")))
        _          <- declared("first")
        (first, _) <- one(bobs, name)
        _          <- bobs.post("/api/repositories", NewRepository(name, settings, first.up.map(_.settings)).toJson)
        (fresh, _) <- one(bobs, name)
        _          <- declared("second")
        (stale, p) <- one(bobs, name)
        blind      <- bobs.post(s"$p/up")
        outdated   <- bobs.post(s"$p/up", first.up.map(_.settings).toJson)
        untouched  <- api.repositories
        seen       <- bobs.post(s"$p/up", stale.up.map(_.settings).toJson)
        (after, _) <- one(bobs, name)
      yield assertTrue(
        !fresh.stale,
        stale.stale,
        blind.status == 409,
        blind.body.contains("changed since you began"),
        outdated.status == 409,
        untouched.exists(r => r.repository == name && r.triggers.map(_.label) == List("second")),
        seen.status == 200,
        after.status == Status.Up,
        after.up.map(_.settings).contains(settings)
      )
    },
    test("not while a run is going, and the page knows which") {
      for
        api       <- fake
        bobs      <- signedIn(bob)
        _         <- save(bobs, "angband/busy")
        (_, path) <- one(bobs, "angband/busy")
        _         <- bobs.post(s"$path/up")
        _         <- api.running("angband/busy", 16)
        (r, _)    <- one(bobs, "angband/busy")
        refused   <- putDown(bobs, "angband/busy")
        (same, _) <- one(bobs, "angband/busy")
        _         <- api.running("angband/busy")
        down      <- putDown(bobs, "angband/busy")
      yield assertTrue(
        r.up.map(_.running).contains(List(16)),
        refused.status == 409,
        refused.body.contains("#16"),
        same.status == Status.Up,
        down.status == 200
      )
    },
    test("the checks are at up, in angband-api's words, and nothing is lost") {
      for
        bobs     <- signedIn(bob)
        organized = Settings(None, List(implement.copy(runAs = RunAs.federated)))
        wanted    = List("angband/alices-own" -> settings, "nowhere/app" -> settings, "angband/org" -> organized)
        answers  <- ZIO.foreach(wanted)((name, s) =>
                     save(bobs, name, s) *> one(bobs, name).flatMap((_, path) => bobs.post(s"$path/up"))
                   )
        now <- repositories(bobs)
      yield assertTrue(
        answers.map(_.status) == List(403, 409, 403),
        answers.head.body.contains("aren't an admin of"),
        wanted.forall((name, _) => now.exists(r => r.repository == name && r.status == Status.Down))
      )
    },
    test("each sees their own, an admin everyone's: to put down, not to put up or change") {
      for
        bobs      <- signedIn(bob)
        alices    <- signedIn(alice)
        _         <- save(bobs, "angband/bobs")
        _         <- save(alices, "angband/alices-own")
        (_, path) <- one(bobs, "angband/bobs")
        _         <- bobs.post(s"$path/up")
        (_, hers) <- one(alices, "angband/alices-own")
        his       <- repositories(bobs)
        (seen, _) <- one(alices, "angband/bobs")
        peek      <- bobs.post(s"$hers/up")
        aliceUp   <- alices.post(s"$hers/up")
        notHis    <- putDown(bobs, "angband/alices-own")
        noRow     <- one(alices, "angband/alices-own")
        taken     <- bobs.put(hers, settings.toJson)
        dropped   <- bobs.delete(hers)
        other      = settings.copy(triggers = List(implement.copy(label = "angband:other")))
        _         <- bobs.post("/api/repositories", NewRepository("angband/bobs", other, Some(settings)).toJson)
        (_, his2) <- one(alices, "angband/bobs")
        notHers   <- alices.post(s"$his2/up") <*> alices.put(his2, settings.toJson)
        _         <- bobs.delete(his2)
        down      <- putDown(alices, "angband/bobs")
        (kept, k) <- one(bobs, "angband/bobs")
        forgotten <- alices.delete(k)
        strangers <- browser
        nobody    <- strangers.get("/api/repositories")
        unsaved   <- save(strangers, "angband/nobodys")
      yield assertTrue(
        his.forall(_.saved.forall(_.addedBy == "bob")),
        !seen.mine,
        seen.up.flatMap(_.declaredBy).contains("bob"),
        seen.status == Status.Up,
        List(taken, dropped, peek, notHis).forall(_.status == 404),
        aliceUp.status == 200,
        noRow._1.up.isDefined,
        notHers._1.status == 404,
        notHers._2.status == 404,
        down.status == 200,
        // His to put up again, though she put it down.
        kept.mine,
        kept.status == Status.Down,
        kept.saved.map(_.settings).contains(settings),
        forgotten.status == 200,
        nobody.status == 401,
        unsaved.status == 401
      )
    },
    test("one that is up already, by someone else or the configuration: told whose, and left alone") {
      for
        api        <- fake
        _          <- api.declare(Some(alice), "angband/hers", RepositoryTrigger("a", List("b"), Some("orca"), Some("labeller")))
        _          <- api.declare(None, "angband/configured", RepositoryTrigger("a", List("b"), Some("orca")))
        bobs       <- signedIn(bob)
        alices     <- signedIn(alice)
        before     <- repositories(bobs)
        _          <- save(bobs, "Angband/Hers") *> save(alices, "angband/configured")
        (r, path)  <- one(bobs, "angband/hers")
        up         <- bobs.post(s"$path/up")
        down       <- putDown(bobs, "angband/hers")
        (c, chart) <- one(alices, "angband/configured")
        configured <- alices.post(s"$chart/up") <*> putDown(alices, "angband/configured")
        forgotten  <- bobs.delete(path)
        still      <- api.repositories
      yield assertTrue(
        !before.exists(r => r.repository == "angband/hers" || r.repository == "angband/configured"),
        r.status == Status.SomeoneElses,
        up.status == 409,
        up.body.contains("alice"),
        down.status == 404,
        c.status == Status.SomeoneElses,
        configured._1.status == 409,
        configured._1.body.contains("configuration"),
        configured._2.status == 409,
        forgotten.status == 200,
        List("angband/hers", "angband/configured").forall(name => still.exists(_.repository == name))
      )
    },
    test("declared without the web UI: up as any other, and the same saved for it is nothing that waits") {
      for
        api        <- fake
        trigger     = RepositoryTrigger("a", List("b", "c d\ne"), Some("orca"), Some("labeller"))
        _          <- api.declare(Some(bob), "angband/cli", trigger)
        bobs       <- signedIn(bob)
        (there, _) <- one(bobs, "angband/cli")
        // As a row from before rows went, or a change stopped half way.
        _        <- ZIO.foreachDiscard(there.up)(u => save(bobs, "angband/cli", u.settings))
        kept     <- ZIO.serviceWithZIO[OnboardingPort](_.list(None))
        (now, _) <- one(bobs, "angband/cli")
        left     <- ZIO.serviceWithZIO[OnboardingPort](_.list(None))
      yield assertTrue(
        there.status == Status.Up,
        there.mine,
        kept.exists(_.repository == "angband/cli"),
        now.status == Status.Up,
        now.saved.isEmpty,
        !left.exists(_.repository == "angband/cli")
      )
    },
    test("what can't be right isn't saved, and one can't be saved twice") {
      for
        bobs  <- signedIn(bob)
        of     = (t: Trigger) => Settings(None, List(t))
        wrong <- ZIO.foreach(
                   List(
                     NewRepository("not-a-repository", settings),
                     NewRepository("a/b?c=d", settings),
                     NewRepository("a/b", of(implement.copy(label = " "))),
                     NewRepository("a/b", of(implement.copy(label = "a,b"))),
                     NewRepository("a/b", of(implement.copy(command = Nil))),
                     NewRepository("a/b", of(implement.copy(profile = None))),
                     NewRepository("a/b", of(implement.copy(runAs = "root"))),
                     NewRepository("a/b", Settings(None, List(implement, implement)))
                   )
                 )(n => bobs.post("/api/repositories", n.toJson))
        first  <- save(bobs, "angband/twice")
        second <- save(bobs, "ANGBAND/Twice")
      yield assertTrue(wrong.forall(_.status == 400), first.status == 200, second.status == 409)
    },
    test("angband-api doesn't answer, or they were suspended: said so, and nothing is saved") {
      for
        api       <- fake
        bobs      <- signedIn(bob)
        _         <- api.down(true)
        down      <- bobs.get("/api/repositories") <*> save(bobs, "angband/never")
        _         <- api.down(false)
        _         <- api.setState(FakeAngbandApi.idOf(bob.githubId), UserState.suspended)
        suspended <- save(bobs, "angband/never")
        _         <- api.setState(FakeAngbandApi.idOf(bob.githubId), UserState.active)
        now       <- signedIn(bob).flatMap(repositories)
      yield assertTrue(
        down._1.status == 503,
        down._2.status == 503,
        suspended.status == 401,
        !now.exists(_.repository == "angband/never")
      )
    },
    test("whose repositories: any user's to read, the ready organizations granted to them only") {
      for
        alices     <- signedIn(alice)
        _          <- alices.put(organization(bob, "org-b"), "")
        state      <- alices.get("/onboard/org-c").map(page => form(page)._1.split("state=").last)
        _          <- alices.post("/api/organizations/org-c/app", GitHubCode("c-org-c", state).toJson)
        installing <- signedIn(bob).flatMap(_.get("/api/owners"))
        _          <- alices.put(organization(bob, "org-c"), "")
        waiting    <- signedIn(bob).flatMap(_.get("/api/owners"))
        _          <- alices.put("/api/organizations/org-c/installation", GitHubInstallation("4711").toJson)
        ready      <- signedIn(bob).flatMap(_.get("/api/owners"))
        _          <- alices.delete(organization(bob, "org-c"))
        _          <- alices.delete(organization(bob, "org-b"))
        _          <- alices.delete("/api/organizations/org-c")
        nobody     <- browser.flatMap(_.get("/api/owners"))
      yield assertTrue(
        installing.body == """{"owners":["angband","org-b"],"others":false}""",
        waiting.body == installing.body,
        ready.body == """{"owners":["angband","org-b","org-c"],"others":false}""",
        nobody.status == 401
      )
    },
    test("an organization's repositories: to whoever is granted it, once GitHub answers") {
      val of = "/api/owners/repositories?owner="
      for
        api     <- fake
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        refused <- bobs.get(s"${of}org-b")
        _       <- alices.put(organization(bob, "org-b"), "")
        granted <- bobs.get(s"${of}Org-B")
        _       <- alices.delete(organization(bob, "org-b"))
        unknown <- bobs.get(s"${of}org-z")
        wrong   <- ZIO.foreach(List("", "..", "a%2Fb", "org-b%2F..%2Fx"))(o => bobs.get(of + o))
        _       <- api.down(true)
        down    <- bobs.get(s"${of}angband")
        _       <- api.down(false)
        nobody  <- browser.flatMap(_.get(s"${of}angband"))
      yield assertTrue(
        refused.status == 403,
        refused.body.contains("an admin hasn't granted you org-b"),
        granted.body == """["angband-spike","Tools"]""",
        unknown.status == 409,
        wrong.forall(_.status == 400),
        down.status == 503,
        nobody.status == 401
      )
    },
    test("the check of a repository says what a start, or putting it up, does") {
      def check(who: Browser, repository: String, use: String) =
        who.get(s"/api/owners/access?repository=$repository&use=$use")
      for
        api      <- fake
        bobs     <- signedIn(bob)
        alices   <- signedIn(alice)
        fine     <- check(bobs, "angband/ORCA", "agent&profile=repo-rw")
        reads    <- check(bobs, "angband/alices-tools", "agent&profile=repo-rw")
        hers     <- check(alices, "angband/alices-tools", "agent&profile=repo-rw")
        profile  <- check(bobs, "angband/orca", "agent&profile=nowhere")
        admin    <- check(bobs, "angband/alices-tools", "declaration")
        path     <- save(bobs, "angband/alices-tools") *> one(bobs, "angband/alices-tools").map(_._2)
        up       <- bobs.post(s"$path/up")
        _        <- bobs.delete(path)
        ungiven  <- check(bobs, "org-b/tools", "declaration")
        _        <- api.declare(Some(alice), "angband/checked")
        declared <- check(bobs, "angband/checked", "declaration")
        wrong    <- ZIO.foreach(List("orca", "angband/..", "angband/a/b"))(check(bobs, _, "agent"))
        other    <- check(bobs, "angband/orca", "other")
        nobody   <- browser.flatMap(check(_, "angband/orca", "agent"))
      yield assertTrue(
        fine.body == """{"repository":"angband/orca"}""",
        reads.status == 403,
        reads.body.contains("you have read access to angband/alices-tools on GitHub; this agent needs write"),
        hers.status == 200,
        profile.status == 400,
        admin.status == 403,
        (admin.status, admin.body) == (up.status, up.body),
        ungiven.status == 403,
        declared.status == 409,
        wrong.forall(_.status == 400),
        other.status == 400,
        nobody.status == 401
      )
    },
    test("the profiles' names") {
      signedIn(bob).flatMap(_.get("/api/profiles")).map(a => assertTrue(a.body == """["orca","repo-rw"]"""))
    }
  ) @@ TestAspect.sequential

  private def settings(b: Browser): Task[Personal] = b.get("/api/settings").flatMap(a => read[Personal](a))

  private def storeSecret(b: Browser, name: String, value: String): Task[Browser.Answer] =
    b.put(s"/api/settings/secrets/$name", SecretValue(value).toJson)

  private val personalSettings = suite("the user's own settings")(
    test("the default credentials, and the secrets by name, with what needs them") {
      for
        alices <- signedIn(alice)
        hers   <- settings(alices)
        nobody <- browser.flatMap(_.get("/api/settings"))
      yield assertTrue(
        hers.providers.map(p => (p.name, p.chosen)) == List(("anthropic", "personal"), ("other", "personal")),
        hers.secrets.map(s => (s.name, s.storedAt.isDefined, s.usedBy)) ==
          List(
            ("CLAUDE_OAUTH", false, List("anthropic: personal")),
            ("NPM_TOKEN", false, Nil),
            ("OTHER_KEY", false, List("other: personal"))
          ),
        nobody.status == 401
      )
    },
    test("a value goes one way: to angband-api, and into no answer nor log") {
      val value = "sk-ant-oat01-a-value-nobody-reads"
      for
        api     <- fake
        bobs    <- signedIn(bob)
        stored  <- storeSecret(bobs, "CLAUDE_OAUTH", value)
        his     <- bobs.get("/api/settings")
        kept    <- api.secretOf(bob, "CLAUDE_OAUTH")
        alices  <- signedIn(alice).flatMap(settings)
        logs    <- ZTestLogger.logOutput
        deleted <- bobs.delete("/api/settings/secrets/CLAUDE_OAUTH")
        gone    <- api.secretOf(bob, "CLAUDE_OAUTH")
        after   <- settings(bobs)
        printed  = logs.map(l => s"${l.message()} ${l.annotations} ${l.cause.prettyPrint}")
      yield assertTrue(
        stored.status == 200,
        kept.contains(value),
        his.body.fromJson[Personal].exists(_.secrets.exists(s => s.name == "CLAUDE_OAUTH" && s.storedAt.isDefined)),
        !his.body.contains(value),
        !stored.body.contains(value),
        printed.exists(_.contains("personal secret CLAUDE_OAUTH: stored by")),
        !printed.exists(_.contains(value)),
        alices.secrets.forall(_.storedAt.isEmpty),
        deleted.status == 200,
        gone.isEmpty,
        after.secrets.forall(_.storedAt.isEmpty)
      )
    },
    test("what can't be stored isn't sent") {
      for
        api     <- fake
        bobs    <- signedIn(bob)
        name    <- storeSecret(bobs, "not-a-name", "x")
        unknown <- storeSecret(bobs, "NOT_PERSONAL", "x")
        empty   <- storeSecret(bobs, "NPM_TOKEN", "")
        long    <- storeSecret(bobs, "NPM_TOKEN", "x" * (SecretValue.maxLength + 1))
        other   <- bobs.put("/api/settings/secrets/NPM_TOKEN", SecretValue("x").toJson, Some("https://evil.example"))
        kept    <- api.secretOf(bob, "NPM_TOKEN")
      yield assertTrue(
        name.status == 400,
        unknown.status == 404,
        empty.status == 400,
        long.status == 400,
        other.status == 403,
        kept.isEmpty
      )
    },
    test("a default credential chosen here is the start form's") {
      for
        bobs    <- signedIn(bob)
        before  <- bobs.get("/api/agent-choices").flatMap(a => read[pages.StartChoices](a))
        chosen  <- bobs.put("/api/settings/credentials", Defaults(Map("anthropic" -> "personal")).toJson)
        after   <- bobs.get("/api/agent-choices").flatMap(a => read[pages.StartChoices](a))
        refused <- bobs.put("/api/settings/credentials", Defaults(Map("anthropic" -> "borrowed")).toJson)
        mine    <- settings(bobs)
        _       <- bobs.put("/api/settings/credentials", Defaults(Map.empty).toJson)
      yield assertTrue(
        before.providersOf("repo-rw").map(_.chosen) == List("federated"),
        chosen.status == 200,
        after.providersOf("repo-rw").map(_.chosen) == List("personal"),
        refused.status == 400,
        mine.providers.map(p => (p.name, p.chosen)) == List(("anthropic", "personal"), ("other", "personal"))
      )
    }
  ) @@ TestAspect.sequential

  private def members(b: Browser): Task[List[Member]] = b.get("/api/users").flatMap(a => read[List[Member]](a))

  private def organization(who: FakeAngbandApi.Account, owner: String): String =
    s"/api/users/${FakeAngbandApi.idOf(who.githubId)}/organizations/$owner"

  private def makeOf(b: Browser, who: FakeAngbandApi.Account, state: String): Task[Browser.Answer] =
    b.put(s"/api/users/${FakeAngbandApi.idOf(who.githubId)}", MemberChange(state).toJson)

  private def organizations(b: Browser): Task[List[GitHubOrganization]] =
    b.get("/api/organizations").flatMap(a => read[List[GitHubOrganization]](a))

  /**
   * The form `onboard/<owner>` answers: where it posts, and the manifest.
   */
  private def form(page: Browser.Answer): (String, String) =
    def attribute(name: String, after: String) =
      val at = page.body.indexOf(after)
      val v  = page.body.indexOf(name + "=\"", at) + name.length + 2
      page.body.substring(v, page.body.indexOf('"', v)).replace("&quot;", "\"").replace("&amp;", "&")
    (attribute("action", "<form"), attribute("value", "name=\"manifest\""))

  private val githubOrganizations = suite("organizations, for the admins (step 14e)")(
    test("onboarded: the page posts the manifest to GitHub, its code keeps the App, installed it's ready; removed") {
      for
        alices    <- signedIn(alice)
        page      <- alices.get("/onboard/org-c?appName=angband-c")
        posted     = form(page)
        state      = posted._1.split("state=").last
        github     = posted._1.split('/').take(3).mkString("/")
        manifest  <- ZIO.fromEither(posted._2.fromJson[Map[String, String]]).orElseFail(RuntimeException(posted._2))
        kept      <- alices.post("/api/organizations/org-c/app", GitHubCode("c-org-c", state).toJson)
        again     <- alices.post("/api/organizations/org-c/app", GitHubCode("c-org-c", state).toJson)
        installed <- alices.put("/api/organizations/org-c/installation", GitHubInstallation("4711").toJson)
        listed    <- organizations(alices)
        removed   <- alices.delete("/api/organizations/org-c")
        after     <- organizations(alices)
      yield assertTrue(
        page.status == 200,
        posted._1.contains("/organizations/org-c/settings/apps/new?state="),
        page.headers
          .get("content-security-policy")
          .exists(p => p.contains(s"form-action $github;") && p.contains("default-src 'none'")),
        manifest.get("redirect_url").contains(s"${Browser.origin}/organizations/org-c"),
        manifest.get("setup_url").contains(s"${Browser.origin}/organizations/org-c"),
        manifest.get("name").contains("angband-c"),
        kept.status == 200,
        kept.body.fromJson[GitHubOrganization].exists(o => o.state == "installing" && o.installUrl.isDefined),
        again.status == 409,
        installed.body.fromJson[GitHubOrganization].exists(_.state == "ready"),
        listed.exists(o => o.owner == "org-c" && o.managed && o.state == "ready"),
        removed.status == 200,
        after.map(_.owner) == List("angband-e2e", "angband", "org-b")
      )
    },
    test("only an admin; the configured and the hand-made ones aren't the pages' to change") {
      for
        alices   <- signedIn(alice)
        bobs     <- signedIn(bob)
        nobody   <- browser
        bobPage  <- bobs.get("/onboard/org-c")
        bobList  <- bobs.get("/api/organizations")
        noPage   <- nobody.get("/onboard/org-c")
        known    <- alices.get("/onboard/org-b")
        notLogin <- alices.get("/onboard/-org")
        longName <- alices.get(s"/onboard/org-c?appName=${"a" * 35}")
        handMade <- alices.delete("/api/organizations/org-b")
        badId    <- alices.put("/api/organizations/org-c/installation", GitHubInstallation("12a").toJson)
        forged   <- alices.post("/api/organizations/org-c/app", GitHubCode("c-org-c", "angorg1.org-c.99").toJson)
      yield assertTrue(
        bobPage.status == 403,
        !bobPage.body.contains("<form"),
        bobPage.headers.get("content-security-policy").exists(_.contains("form-action 'none'")),
        bobList.status == 403,
        noPage.status == 401,
        known.status == 409,
        known.body.contains("Angband knows org-b already"),
        notLogin.status == 400,
        longName.status == 400,
        handMade.status == 409,
        badId.status == 400,
        forged.status == 400
      )
    },
    test("linked to an Anthropic organization that is ready, or to none; never the configuration's own (step 16c)") {
      for
        alices     <- signedIn(alice)
        bobs       <- signedIn(bob)
        choices    <- alices.get("/api/anthropic-organizations")
        bobChoices <- bobs.get("/api/anthropic-organizations")
        linked     <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(Some("acme")).toJson)
        listed     <- organizations(alices)
        refused    <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(Some("other")).toJson)
        own        <- alices.put("/api/organizations/angband-e2e/anthropic", AnthropicChoice(Some("acme")).toJson)
        badName    <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(Some("Acme")).toJson)
        bobLinks   <- bobs.put("/api/organizations/org-b/anthropic", AnthropicChoice(None).toJson)
        unlinked   <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(None).toJson)
      yield assertTrue(
        choices.status == 200,
        choices.body.fromJson[List[AnthropicOrganization]].exists(_.map(_.name) == List("acme", "other")),
        bobChoices.status == 403,
        linked.body
          .fromJson[GitHubOrganization]
          .exists(_.anthropic.exists(l => l.name.contains("acme") && l.state == "ready")),
        listed.exists(o =>
          o.owner == "angband-e2e" && o.anthropic.isEmpty && o.detail.exists(_.contains("catalog's own"))
        ),
        refused.status == 409,
        refused.body.contains("isn't ready"),
        own.status == 409,
        badName.status == 400,
        bobLinks.status == 403,
        unlinked.body.fromJson[GitHubOrganization].exists(_.anthropic.exists(_.state == "none"))
      )
    },
    test("an admin adds an Anthropic organization, and removes one added here that none links (step 17e)") {
      val beta = AnthropicNew("beta", "org-beta", "fdrl_beta0000", Some("wrkspc_beta0000"))
      for
        alices   <- signedIn(alice)
        bobs     <- signedIn(bob)
        bobAdds  <- bobs.post("/api/anthropic-organizations", beta.toJson)
        badRule  <- alices.post("/api/anthropic-organizations", beta.copy(federationRuleId = "rule").toJson)
        taken    <- alices.post("/api/anthropic-organizations", beta.copy(name = "other").toJson)
        added    <- alices.post("/api/anthropic-organizations", beta.toJson)
        _        <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(Some("beta")).toJson)
        listed   <- alices.get("/api/anthropic-organizations")
        linked   <- alices.delete("/api/anthropic-organizations/beta")
        operator <- alices.delete("/api/anthropic-organizations/other")
        _        <- alices.put("/api/organizations/org-b/anthropic", AnthropicChoice(None).toJson)
        bobGone  <- bobs.delete("/api/anthropic-organizations/beta")
        removed  <- alices.delete("/api/anthropic-organizations/beta")
        after    <- alices.get("/api/anthropic-organizations")
      yield assertTrue(
        bobAdds.status == 403,
        badRule.status == 400,
        taken.status == 409,
        added.body.fromJson[AnthropicOrganization].exists(a => a.state == "checking" && a.managed),
        listed.body
          .fromJson[List[AnthropicOrganization]]
          .exists(_.exists(a => a.name == "beta" && a.state == "ready" && a.linkedBy == List("org-b"))),
        linked.status == 409,
        linked.body.contains("unlink it first"),
        operator.status == 409,
        bobGone.status == 403,
        removed.status == 200 || removed.status == 204,
        after.body.fromJson[List[AnthropicOrganization]].exists(_.map(_.name) == List("acme", "other"))
      )
    },
    test(
      "an admin adds a Google Cloud project, links an organization to it when it's ready, and removes it (step 18e)"
    ) {
      val beta = GoogleNew("beta", "beta-gemini", "100000000002", "angband", "cluster")
      for
        alices   <- signedIn(alice)
        bobs     <- signedIn(bob)
        bobLists <- bobs.get("/api/google-cloud-projects")
        bobAdds  <- bobs.post("/api/google-cloud-projects", beta.toJson)
        badId    <- alices.post("/api/google-cloud-projects", beta.copy(projectNumber = "one").toJson)
        taken    <- alices.post("/api/google-cloud-projects", beta.copy(name = "gemini-old").toJson)
        added    <- alices.post("/api/google-cloud-projects", beta.toJson)
        bobLinks <- bobs.put("/api/organizations/org-b/google", GoogleChoice(Some("beta")).toJson)
        refused  <- alices.put("/api/organizations/org-b/google", GoogleChoice(Some("gemini-old")).toJson)
        own      <- alices.put("/api/organizations/angband-e2e/google", GoogleChoice(Some("beta")).toJson)
        badName  <- alices.put("/api/organizations/org-b/google", GoogleChoice(Some("Beta")).toJson)
        made     <- alices.put("/api/organizations/org-b/google", GoogleChoice(Some("beta")).toJson)
        listed   <- alices.get("/api/google-cloud-projects")
        linked   <- alices.delete("/api/google-cloud-projects/beta")
        operator <- alices.delete("/api/google-cloud-projects/gemini-old")
        unlinked <- alices.put("/api/organizations/org-b/google", GoogleChoice(None).toJson)
        bobGone  <- bobs.delete("/api/google-cloud-projects/beta")
        removed  <- alices.delete("/api/google-cloud-projects/beta")
        after    <- alices.get("/api/google-cloud-projects")
      yield assertTrue(
        List(bobLists, bobAdds, bobLinks, bobGone).forall(_.status == 403),
        List(badId, badName).forall(_.status == 400),
        List(taken, refused, own, linked, operator).forall(_.status == 409),
        added.body.fromJson[GoogleProject].exists(p => p.state == "checking" && p.managed),
        refused.body.contains("isn't ready"),
        made.body
          .fromJson[GitHubOrganization]
          .exists(o =>
            o.google.exists(l => l.name.contains("beta") && l.state == "ready") && o.anthropic.exists(_.state == "none")
          ),
        listed.body
          .fromJson[List[GoogleProject]]
          .exists(_.exists(p => p.name == "beta" && p.state == "ready" && p.linkedBy == List("org-b"))),
        !listed.body.contains("beta-gemini"),
        linked.body.contains("unlink it first"),
        unlinked.body.fromJson[GitHubOrganization].exists(_.google.exists(_.state == "none")),
        removed.status == 200 || removed.status == 204,
        after.body.fromJson[List[GoogleProject]].exists(_.map(_.name) == List("gemini-dev", "gemini-old"))
      )
    },
    test("whom a link gives access at once: the active users granted the organization's access there") {
      def member(github: String, state: String, federated: Federated*) =
        Member(java.util.UUID.randomUUID, github, 1, state, you = false, federated.toList, Nil)
      val all = List(
        member("alice", "active", Federated("Org-B", agents = true, runs = true), Federated("angband", true, false)),
        member("bob", "active", Federated("org-b", agents = false, runs = true)),
        member("carol", "suspended", Federated("org-b", agents = true, runs = true)),
        member("dan", "active")
      )
      assertTrue(Federated.grantedIn("org-b", all) == List("alice (agents and runs)", "bob (runs)"))
    }
  )

  private def mine(b: Browser): Task[MyOnboardings] =
    b.get("/api/onboardings").flatMap(a => read[MyOnboardings](a))

  private def askedFor(b: Browser): Task[List[WaitingOrganization]] =
    b.get("/api/organization-requests").flatMap(a => read[List[WaitingOrganization]](a))

  /**
   * They ask for `owner`, say yes on GitHub's page as `there`, and come back:
   * the first answer, and the last.
   */
  private def askFor(
    b: Browser,
    owner: String,
    there: FakeAngbandApi.Account,
    message: Option[String] = None
  ): ZIO[FakeAngbandApi, Throwable, Browser.Answer] =
    for
      github <- fake
      asked  <- b.post("/api/organization-requests", NewOrganizationRequest(owner, message).toJson)
      page   <- read[LoginStarted](asked).flatMap(p => ZIO.fromEither(zio.http.URL.decode(p.url)))
      one     = (name: String) => page.queryParams.getAll(name).head
      to     <- github.approve(there, one("state"), one("code_challenge"))
      back   <- b.back(to)
    yield back

  private val organizationRequests = suite("organizations someone asks for (plans/organization-requests.md)")(
    test("asked by its owner, accepted by an admin, and onboarded by its owner, who works there") {
      for
        alices    <- signedIn(alice)
        bobs      <- signedIn(bob)
        back      <- askFor(bobs, "Bobs-Org", bob, Some(" let me in "))
        asked     <- mine(bobs)
        seen      <- askedFor(alices)
        early     <- bobs.get("/onboard/Bobs-Org?from=onboardings")
        self      <- bobs.post(s"/api/organization-requests/${seen.head.id}/accept")
        yes       <- alices.post(s"/api/organization-requests/${seen.head.id}/accept")
        twice     <- alices.post(s"/api/organization-requests/${seen.head.id}/accept")
        none      <- askedFor(alices)
        accepted  <- mine(bobs)
        reminded  <- whoAmI(bobs)
        page      <- bobs.get("/onboard/Bobs-Org?from=onboardings")
        posted     = form(page)
        state      = posted._1.split("state=").last
        manifest  <- ZIO.fromEither(posted._2.fromJson[Map[String, String]]).orElseFail(RuntimeException(posted._2))
        kept      <- bobs.post("/api/organizations/Bobs-Org/app", GitHubCode("c-Bobs-Org", state).toJson)
        installed <- bobs.put("/api/organizations/Bobs-Org/installation", GitHubInstallation("4711").toJson)
        other     <- bobs.put("/api/organizations/Bobs-Org/installation", GitHubInstallation("4712").toJson)
        done      <- mine(bobs)
        over      <- whoAmI(bobs)
        alicesOwn <- mine(alices)
        granted   <- members(alices).map(_.find(_.github == "bob").map(_.organizations))
        _         <- alices.delete("/api/organizations/Bobs-Org")
      yield assertTrue(
        back.status == 302,
        back.location.contains("/onboardings"),
        !back.cookies.exists(_.startsWith(Cookies.session)),
        asked.requests.map(r => (r.owner, r.refused)) == List(("Bobs-Org", false)),
        seen.map(r => (r.owner, r.github, r.message, r.verified)) == List(
          ("Bobs-Org", "bob", Some("let me in"), true)
        ),
        early.status == 403,
        self.status == 403,
        yes.status == 200,
        twice.status == 404,
        none.isEmpty,
        accepted.requests.isEmpty,
        accepted.accepted.map(o => (o.owner, o.state, o.expiresAt.isDefined)) == List(("Bobs-Org", "approved", true)),
        reminded.map(_.onboarding).contains(List("Bobs-Org")),
        page.status == 200,
        page.body.contains("href=\"/onboardings\""),
        manifest.get("redirect_url").contains(s"${Browser.origin}/onboardings/Bobs-Org"),
        manifest.get("setup_url").contains(s"${Browser.origin}/onboardings/Bobs-Org"),
        kept.status == 200,
        installed.status == 200,
        other.status == 403,
        done.accepted.map(_.state) == List("ready"),
        over.map(_.onboarding).contains(Nil),
        alicesOwn == MyOnboardings(Nil, Nil),
        granted.exists(_.contains("bobs-org"))
      )
    },
    test("not its owner, another GitHub account, no on GitHub, or taken: no request, and the page is told why") {
      def failed(a: Browser.Answer) = a.location.map(_.stripPrefix("/onboardings?failed="))
      for
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        theirs  <- askFor(bobs, "theirs-org", bob)
        wrong   <- askFor(bobs, "bobs-org", alice)
        started <- bobs.post("/api/organization-requests", NewOrganizationRequest("bobs-org", None).toJson)
        url     <- read[LoginStarted](started)
        state    = url.url.split("state=").last.takeWhile(_ != '&')
        no      <- bobs.back(s"/login/callback?error=access_denied&state=$state")
        reused  <- bobs.back(s"/login/callback?code=x&state=$state")
        known   <- bobs.post("/api/organization-requests", NewOrganizationRequest("org-b", None).toJson)
        bad     <- bobs.post("/api/organization-requests", NewOrganizationRequest("-org", None).toJson)
        nobody  <- browser.flatMap(_.post("/api/organization-requests", NewOrganizationRequest("x", None).toJson))
        asked   <- mine(bobs)
        seen    <- askedFor(alices)
      yield assertTrue(
        failed(theirs).contains("not_owner"),
        failed(wrong).contains("wrong_account"),
        failed(no).contains("declined"),
        reused.location.contains("/?failed=expired"),
        known.status == 409,
        bad.status == 400,
        nobody.status == 401,
        asked.requests.isEmpty,
        seen.isEmpty
      )
    },
    test("GitHub can't say: the admin sees it; refused, its person reads why, and may ask again or dismiss it") {
      for
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        _       <- askFor(bobs, "closed-org", bob)
        seen    <- askedFor(alices)
        id       = seen.head.id
        another <- alices.post("/api/organization-requests", NewOrganizationRequest("Closed-Org", None).toJson)
        again   <- bobs.post("/api/organization-requests", NewOrganizationRequest("closed-org", None).toJson)
        bobSees <- bobs.get("/api/organization-requests")
        bobNo   <- bobs.post(s"/api/organization-requests/$id/refuse", Refusal(None).toJson)
        no      <- alices.post(s"/api/organization-requests/$id/refuse", Refusal(Some("who are you?")).toJson)
        twice   <- alices.post(s"/api/organization-requests/$id/accept")
        told    <- mine(bobs)
        _       <- askFor(bobs, "closed-org", bob)
        anew    <- mine(bobs)
        notHers <- alices.delete(s"/api/organization-requests/${anew.requests.head.id}")
        taken   <- bobs.delete(s"/api/organization-requests/${anew.requests.head.id}")
        none    <- mine(bobs)
      yield assertTrue(
        seen.map(r => (r.owner, r.verified)) == List(("closed-org", false)),
        another.status == 409,
        another.body.contains("Someone else"),
        again.status == 409,
        again.body.contains("You asked"),
        bobSees.status == 403,
        bobNo.status == 403,
        no.status == 200,
        twice.status == 409,
        told.requests.map(r => (r.refused, r.reason)) == List((true, Some("who are you?"))),
        anew.requests.map(_.refused) == List(false),
        notHers.status == 404,
        taken.status == 200,
        none.requests.isEmpty
      )
    },
    test("removed, its App's key is an admin's to delete, once; until then it stops the next onboarding") {
      def app(b: Browser) =
        for
          page <- b.get("/onboard/Key-Org")
          state = form(page)._1.split("state=").last
          kept <- b.post("/api/organizations/Key-Org/app", GitHubCode("c-Key-Org", state).toJson)
        yield kept
      for
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        made    <- app(alices)
        early   <- alices.delete("/api/organizations/Key-Org/key")
        _       <- alices.delete("/api/organizations/Key-Org")
        stopped <- app(alices)
        bobNo   <- bobs.delete("/api/organizations/Key-Org/key")
        deleted <- alices.delete("/api/organizations/key-org/key")
        twice   <- alices.delete("/api/organizations/Key-Org/key")
        again   <- app(alices)
        _       <- alices.delete("/api/organizations/Key-Org")
        _       <- alices.delete("/api/organizations/Key-Org/key")
      yield assertTrue(
        made.status == 200,
        early.status == 409,
        stopped.status == 409,
        bobNo.status == 403,
        deleted.status == 200,
        twice.status == 404,
        again.status == 200
      )
    },
    test("too late: its person can't go on, an admin accepts them again; taken back, the grant goes too") {
      for
        api    <- fake
        alices <- signedIn(alice)
        bobs   <- signedIn(bob)
        _      <- askFor(bobs, "late-org", bob)
        id     <- askedFor(alices).map(_.head.id)
        _      <- alices.post(s"/api/organization-requests/$id/accept")
        _      <- api.expire("late-org")
        late   <- bobs.get("/onboard/late-org?from=onboardings")
        quiet  <- whoAmI(bobs)
        bobs2  <- bobs.put(
                   "/api/organizations/late-org/approval",
                   Onboarder(FakeAngbandApi.idOf(bob.githubId)).toJson
                 )
        again <- alices.put(
                   "/api/organizations/late-org/approval",
                   Onboarder(FakeAngbandApi.idOf(bob.githubId)).toJson
                 )
        page    <- bobs.get("/onboard/late-org?from=onboardings")
        removed <- alices.delete("/api/organizations/late-org")
        after   <- bobs.get("/onboard/late-org?from=onboardings")
        granted <- members(alices).map(_.find(_.github == "bob").map(_.organizations))
      yield assertTrue(
        late.status == 409,
        late.body.contains("ask an admin to accept it again"),
        quiet.map(_.onboarding).contains(Nil),
        bobs2.status == 403,
        again.status == 200,
        page.status == 200,
        removed.status == 200,
        after.status == 403,
        granted.exists(!_.contains("late-org"))
      )
    }
  ) @@ TestAspect.sequential

  private val users = suite("the users, for the admins")(
    test("an admin sees everyone, and which one is them; nobody else does") {
      for
        alices <- signedIn(alice)
        all    <- members(alices)
        bobs   <- signedIn(bob).flatMap(_.get("/api/users"))
        nobody <- browser.flatMap(_.get("/api/users"))
      yield assertTrue(
        all.map(m => (m.github, m.state, m.you)).take(3) ==
          List(("alice", "active", true), ("bob", "active", false), ("carol", "suspended", false)),
        bobs.status == 403,
        nobody.status == 401
      )
    },
    test("suspended from the page, their next call fails; let back in, they log in again") {
      for
        alices    <- signedIn(alice)
        bobs      <- signedIn(bob)
        before    <- bobs.get("/api/agents")
        suspended <- makeOf(alices, bob, "suspended")
        refused   <- bobs.get("/api/agents")
        shown     <- members(alices)
        back      <- makeOf(alices, bob, "active")
        again     <- signedIn(bob).flatMap(_.get("/api/agents"))
      yield assertTrue(
        before.status == 200,
        suspended.status == 200,
        suspended.body.fromJson[Member].exists(_.state == "suspended"),
        refused.status == 401,
        shown.exists(m => m.github == "bob" && m.state == "suspended"),
        back.status == 200,
        again.status == 200
      )
    },
    test("not their own state, not one that isn't, and not by a user") {
      for
        api     <- fake
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        own     <- makeOf(alices, alice, "suspended")
        pending <- makeOf(alices, bob, "pending")
        byBob   <- makeOf(bobs, carol, "active")
        other   <- alices.put(
                   s"/api/users/${FakeAngbandApi.idOf(bob.githubId)}",
                   MemberChange("suspended").toJson,
                   Some("https://evil.example")
                 )
        after <- api.users
      yield assertTrue(
        own.status == 409,
        pending.status == 400,
        byBob.status == 403,
        other.status == 403,
        after.find(_.github == "carol").exists(_.state == UserState.suspended),
        after.find(_.github == "bob").exists(_.state == UserState.active),
        after.find(_.github == "alice").exists(_.state == UserState.active)
      )
    },
    test("the organization's Claude access: granted per organization, shown, taken back; only by an admin") {
      def grant(b: Browser, who: FakeAngbandApi.Account, owner: String, agents: Boolean, runs: Boolean) =
        b.put(s"/api/users/${FakeAngbandApi.idOf(who.githubId)}/federated/$owner", FederatedChange(agents, runs).toJson)
      for
        alices   <- signedIn(alice)
        bobs     <- signedIn(bob)
        early    <- grant(alices, bob, "Org-B", agents = true, runs = false)
        _        <- alices.put(organization(bob, "Org-B"), "")
        granted  <- grant(alices, bob, "Org-B", agents = true, runs = false)
        shown    <- members(alices)
        byBob    <- grant(bobs, bob, "Org-B", agents = true, runs = true)
        badOwner <- grant(alices, bob, "not_a_login", agents = true, runs = false)
        taken    <- grant(alices, bob, "org-b", agents = false, runs = false)
      yield assertTrue(
        early.status == 409,
        granted.status == 200,
        granted.body
          .fromJson[Member]
          .exists(_.federated == List(Federated("org-b", agents = true, runs = false))),
        shown.find(_.github == "bob").exists(_.federated.map(_.owner) == List("org-b")),
        byBob.status == 403,
        badOwner.status == 400,
        taken.status == 200,
        taken.body.fromJson[Member].exists(_.federated.isEmpty)
      )
    },
    test("the organizations they work in: granted, shown, taken back with the Claude access; only by an admin") {
      for
        alices  <- signedIn(alice)
        bobs    <- signedIn(bob)
        granted <- alices.put(organization(bob, "Org-B"), "")
        _       <- alices.put(
               s"/api/users/${FakeAngbandApi.idOf(bob.githubId)}/federated/org-b",
               FederatedChange(true, false).toJson
             )
        shown    <- members(alices)
        byBob    <- bobs.put(organization(bob, "angband-e2e"), "")
        backBob  <- bobs.delete(organization(bob, "org-b"))
        unknown  <- alices.put(organization(bob, "org-z"), "")
        badLogin <- alices.put(organization(bob, "not_a_login"), "")
        taken    <- alices.delete(organization(bob, "org-b"))
      yield assertTrue(
        granted.body.fromJson[Member].exists(_.organizations == List("angband", "org-b")),
        shown.find(_.github == "bob").exists(m => m.organizations == List("angband", "org-b") && m.federated.nonEmpty),
        byBob.status == 403,
        backBob.status == 403,
        unknown.status == 409,
        badLogin.status == 400,
        taken.status == 200,
        taken.body.fromJson[Member].exists(m => m.organizations == List("angband") && m.federated.isEmpty)
      )
    }
  ) @@ TestAspect.sequential

  private def profilesOf(who: Browser): Task[List[profiles.AgentProfile]] =
    who.get("/api/agent-profiles").map(_.body.fromJson[List[profiles.AgentProfile]].getOrElse(Nil))

  private val sbt = profiles.ProfileSettings(
    None,
    List("GITHUB_APP_RW", "MAVEN"),
    List("GITHUB_APP_RW"),
    List("github.com", "repo1.maven.org"),
    List(profiles.EnvVar("GH_TOKEN", "ANGBAND_PH_GITHUB_APP_RW")),
    Some("10Gi"),
    false
  )

  private def saving(who: Browser, name: String, settings: profiles.ProfileSettings) =
    who.post("/api/agent-profiles", profiles.NewAgentProfile(name, settings).toJson)

  private val agentProfiles = suite("the profiles, for the admins")(
    test("the images: added, inspected again, removed by an admin; a profile only has a listed one with its harness") {
      def images(who: Browser)             = who.get("/api/agent-images").flatMap(a => read[AgentImages](a))
      def add(who: Browser, image: String) = who.post("/api/agent-images", NewAgentImage(image).toJson)
      val full                             = "ghcr.io/acme/agent-antigravity:2"
      val named                            = sbt.copy(image = Some(full), harness = Some("antigravity"))
      for
        alices   <- signedIn(alice)
        bobs     <- signedIn(bob)
        before   <- images(alices)
        byBob    <- ZIO.foreach(List(bobs.get("/api/agent-images"), add(bobs, full)))(identity)
        early    <- saving(alices, "imaged", named) *> alices.post("/api/agent-profiles/imaged/apply")
        added    <- add(alices, s" $full ").flatMap(a => read[AgentImage](a))
        twice    <- add(alices, full)
        registry <- add(alices, "evil.example/agent:1")
        empty    <- add(alices, " ")
        applied  <- alices.post("/api/agent-profiles/imaged/apply")
        after    <- images(alices)
        path      = s"/api/agent-images/${added.name}"
        bobs2    <- ZIO.foreach(List(bobs.post(s"$path/inspect"), bobs.delete(path)))(identity)
        again    <- alices.post(s"$path/inspect").flatMap(a => read[AgentImage](a))
        used     <- alices.delete(path)
        wrong    <-
          alices.post("/api/agent-profiles", profiles.NewAgentProfile("wrong", sbt.copy(image = Some(full))).toJson)
        refused <- alices.post("/api/agent-profiles/wrong/apply")
        ours    <- alices.delete(s"/api/agent-images/${before.images.filterNot(_.managed).head.name}")
        badName <- alices.delete("/api/agent-images/Not_A_Name")
        none    <- alices.delete("/api/agent-images/nothing")
        _       <- alices.post("/api/agent-profiles/imaged/remove")
        removed <- alices.delete(path)
        last    <- images(alices)
        _       <- ZIO.foreachDiscard(List("imaged", "wrong"))(n => alices.delete(s"/api/agent-profiles/$n"))
      yield assertTrue(
        before.enforced && before.unlisted.isEmpty && before.images.exists(_.state == "refused"),
        (byBob ++ bobs2).forall(_.status == 403),
        early.status == 400 && early.body.contains("isn't one agents may run"),
        added.image == full && added.state == "inspecting" && added.managed,
        twice.status == 409,
        registry.status == 400 && registry.body.contains("registry"),
        empty.status == 400,
        applied.status == 200,
        after.images.exists(i => i.image == full && i.harnesses == List("antigravity") && i.profiles == List("imaged")),
        again.state == "inspecting",
        used.status == 409 && used.body.contains("imaged"),
        wrong.status == 200,
        refused.status == 400 && refused.body.contains("harness claude"),
        ours.status == 409,
        badName.status == 400,
        none.status == 404,
        removed.status == 200 || removed.status == 204,
        last == before
      )
    },
    test("saved, nothing is in the cluster; applied, it is, as the admin; changed, it says so until applied again") {
      for
        alices  <- signedIn(alice)
        saved   <- saving(alices, "sbt", sbt)
        first   <- profilesOf(alices)
        applied <- alices.post("/api/agent-profiles/sbt/apply")
        second  <- profilesOf(alices)
        fewer    = sbt.copy(hosts = List("github.com"))
        changed <- alices.post("/api/agent-profiles", profiles.NewAgentProfile("sbt", fewer, Some(sbt)).toJson)
        third   <- profilesOf(alices)
        again   <- alices.post("/api/agent-profiles/sbt/apply")
        fourth  <- profilesOf(alices)
        bobs    <- signedIn(bob).flatMap(_.get("/api/profiles"))
      yield
        val status = (l: List[profiles.AgentProfile]) => l.find(_.name == "sbt").map(_.status)
        assertTrue(
          saved.status == 200,
          status(first).contains(profiles.Status.Saved),
          first.filter(_.status == profiles.Status.Configuration).map(_.name) == List("orca", "repo-rw"),
          applied.status == 200,
          status(second).contains(profiles.Status.Applied),
          second.find(_.name == "sbt").exists(_.saved.isEmpty),
          // The image it leaves to the cluster is said, and isn't among its settings.
          second.find(_.name == "sbt").flatMap(_.applied).exists(a => a.settings == sbt && a.image.nonEmpty && a.exact),
          second.find(_.name == "sbt").flatMap(_.applied).flatMap(_.declaredBy).contains("alice"),
          changed.status == 200,
          status(third).contains(profiles.Status.Changed),
          !third.exists(_.stale),
          again.status == 200,
          status(fourth).contains(profiles.Status.Applied),
          fourth.find(_.name == "sbt").flatMap(_.applied).map(_.settings).contains(fewer),
          bobs.body.contains("sbt") // the start form offers it
        )
    },
    test("a profile names its harness: kept, applied, and its agents are offered its credentials only") {
      for
        alices  <- signedIn(alice)
        named    = sbt.copy(harness = Some("antigravity"))
        _       <- saving(alices, "named", named)
        waiting <- profilesOf(alices)
        _       <- alices.post("/api/agent-profiles/named/apply")
        live    <- profilesOf(alices)
        choices <- alices.get("/api/agent-choices").flatMap(a => read[pages.StartChoices](a))
        _       <- saving(alices, "unknown", sbt.copy(harness = Some("nobodys")))
        unknown <- alices.post("/api/agent-profiles/unknown/apply")
        badName <- saving(alices, "bad", sbt.copy(harness = Some("Not A Name")))
        // The default one, by naming none: said, and not among its settings.
        _    <- alices.post("/api/agent-profiles", profiles.NewAgentProfile("named", sbt, Some(named)).toJson)
        both <- profilesOf(alices)
        _    <- alices.post("/api/agent-profiles/named/apply")
        back <- profilesOf(alices)
      yield
        def one(l: List[profiles.AgentProfile]) = l.find(_.name == "named")
        assertTrue(
          one(waiting).flatMap(_.saved).map(_.settings).contains(named),
          one(live).flatMap(_.applied).exists(a => a.settings == named && a.harness.contains("antigravity")),
          choices.providersOf("named").map(_.name) == List("other"),
          choices.providersOf("repo-rw").map(_.name) == List("anthropic"),
          unknown.status == 400,
          unknown.body.contains("no harness nobodys"),
          badName.status == 400,
          one(both).map(_.status).contains(profiles.Status.Changed),
          one(back).flatMap(_.applied).exists(a => a.settings == sbt && a.harness.contains("claude"))
        )
    },
    test("what a profile may choose from: the providers' hosts, the catalog's secrets, the harnesses") {
      for
        alices <- signedIn(alice)
        got    <- alices.get("/api/providers")
      yield assertTrue(
        got.status == 200,
        got.body
          .fromJson[profiles.Boundary]
          .exists(b =>
            b.hosts.contains("github.com") && b.secrets.exists(_.contains("MAVEN")) &&
              b.harnesses.exists(_.map(h => (h.name, h.default)) == List(("claude", true), ("antigravity", false)))
          )
      )
    },
    test(
      "refused, in words: its shape when saved, the boundary when applied; removed, its settings are saved"
    ) {
      for
        alices  <- signedIn(alice)
        value   <- saving(alices, "leaky", sbt.copy(env = List(profiles.EnvVar("GH_TOKEN", "ghp_value"))))
        badName <- saving(alices, "Not_A_Name", sbt)
        _       <- saving(alices, "wide", sbt.copy(hosts = List("github.com", "exfiltrate.example.com")))
        wide    <- alices.post("/api/agent-profiles/wide/apply")
        _       <- saving(alices, "gone", sbt)
        _       <- alices.post("/api/agent-profiles/gone/apply")
        applied <- alices.delete("/api/agent-profiles/gone")
        removed <- alices.post("/api/agent-profiles/gone/remove")
        listed  <- profilesOf(alices)
        forgot  <- alices.delete("/api/agent-profiles/gone")
        twice   <- alices.post("/api/agent-profiles/gone/remove")
        after   <- profilesOf(alices)
      yield assertTrue(
        value.status == 400,
        value.body.contains("never a value"),
        badName.status == 400,
        wide.status == 400,
        wide.body.contains("exfiltrate.example.com"),
        applied.status == 404, // nothing waits: nothing to forget
        removed.status == 200,
        listed.find(_.name == "gone").map(_.status).contains(profiles.Status.Saved),
        listed.find(_.name == "gone").flatMap(_.saved).map(_.settings).contains(sbt),
        forgot.status == 200,
        twice.status == 200,
        !after.exists(_.name == "gone")
      )
    },
    test("saved under a configuration profile's name, it waits: applied only once the configuration lets it go") {
      for
        alices  <- signedIn(alice)
        saved   <- saving(alices, "orca", sbt)
        listed  <- profilesOf(alices)
        applied <- alices.post("/api/agent-profiles/orca/apply")
        removed <- alices.post("/api/agent-profiles/orca/remove")
        forgot  <- alices.delete("/api/agent-profiles/orca")
        after   <- profilesOf(alices)
      yield
        val orca = listed.find(_.name == "orca")
        assertTrue(
          saved.status == 200,
          orca.map(_.status).contains(profiles.Status.Configuration),
          orca.flatMap(_.saved).map(_.settings).contains(sbt),
          applied.status == 409,
          applied.body.contains("configuration"),
          removed.status == 409,
          forgot.status == 200,
          after.find(_.name == "orca").exists(p => p.saved.isEmpty && p.status == profiles.Status.Configuration)
        )
    },
    test("a user sees none of it, and changes nothing") {
      for
        bobs    <- signedIn(bob)
        list    <- bobs.get("/api/agent-profiles")
        bounds  <- bobs.get("/api/providers")
        save    <- saving(bobs, "bobs", sbt)
        applied <- bobs.post("/api/agent-profiles/sbt/remove")
        nobody  <- browser.flatMap(_.get("/api/agent-profiles"))
        alices  <- signedIn(alice).flatMap(profilesOf)
      yield assertTrue(
        list.status == 403,
        bounds.status == 403,
        save.status == 403,
        applied.status == 403,
        nobody.status == 401,
        alices.map(_.name) == List("orca", "repo-rw")
      )
    }
  ) @@ TestAspect.sequential

  def spec = suite("the browser's API")(
    loggingIn,
    joining,
    suite("live")(
      agents,
      starting,
      runs,
      onboarding,
      personalSettings,
      users,
      agentProfiles,
      githubOrganizations,
      organizationRequests
    ) @@ TestAspect.sequential,
    guards
  ).provide(
    FakeAngbandApi.layer(s"${Browser.origin}/login/callback"),
    AngbandClientLive.layer,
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
    pages.StartServiceLive.layer,
    app
  ) @@ TestAspect.withLiveClock @@ TestAspect.timeout(2.minutes)
