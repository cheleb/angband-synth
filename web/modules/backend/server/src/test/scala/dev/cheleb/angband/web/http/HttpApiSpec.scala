package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.agent as pages
import dev.cheleb.angband.web.config.ServerConfig
import dev.cheleb.angband.web.domain.registration.RegistrationPort
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.fake.FakeAngbandApi
import dev.cheleb.angband.web.fake.FakeAngbandApi.{alice, bob, carol, dan, erin}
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
    HttpApi.endpoints.map(Server.routes(ServerConfig(8080, docs = false, Browser.origin), _))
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
        back.location.contains("/login"),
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
      yield assertTrue(back.location.contains("/login?failed=suspended"), kept.isEmpty)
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
        List(without, others, again).forall(_.location.contains("/login?failed=expired")),
        kept.isEmpty
      )
    },
    test("refused on GitHub") {
      for
        bobs       <- browser
        (state, _) <- bobs.start()
        back       <- bobs.get(s"/login/callback?error=access_denied&state=$state")
      yield assertTrue(back.location.contains("/login?failed=refused"))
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
      yield assertTrue(before.nonEmpty, after.isEmpty, back.location.contains("/login?failed=suspended"))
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
        answers <- ZIO.foreach(List("/", "/login", "/api/session", "/login/callback", "/nope"))(bobs.get)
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
        hers.map(a => (a.name, a.repository, a.state)) == List(("orca", "angband/orca", "ready")),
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

  private val aRun = Run("orca-x7k2p", "angband/orca", "running", trigger = Some(RunTrigger("angband:implement", 42)))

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
  def spec = suite("the browser's API")(
    loggingIn,
    joining,
    suite("live")(agents, runs) @@ TestAspect.sequential,
    guards
  ).provide(
    FakeAngbandApi.layer(s"${Browser.origin}/login/callback"),
    AngbandClientLive.layer,
    RegistrationsInMemory.layer,
    InMemorySessionStore.layer[Session],
    InMemorySessionStore.layer[LoginInProgress],
    SessionServiceLive.layer,
    RegistrationServiceLive.layer,
    app
  ) @@ TestAspect.withLiveClock @@ TestAspect.timeout(2.minutes)
