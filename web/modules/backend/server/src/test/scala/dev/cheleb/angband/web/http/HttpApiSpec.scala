package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.config.ServerConfig
import dev.cheleb.angband.web.domain.registration.RegistrationPort
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.fake.FakeAngbandApi
import dev.cheleb.angband.web.fake.FakeAngbandApi.{alice, bob, carol, dan, erin}
import dev.cheleb.angband.web.registration.*
import dev.cheleb.angband.web.session.*
import zio.*
import zio.http.{Response, Routes}
import zio.json.*
import zio.test.*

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

  def spec = suite("the browser's API")(loggingIn, joining, guards).provide(
    FakeAngbandApi.layer(s"${Browser.origin}/login/callback"),
    AngbandClientLive.layer,
    RegistrationsInMemory.layer,
    InMemorySessionStore.layer[Session],
    InMemorySessionStore.layer[LoginInProgress],
    SessionServiceLive.layer,
    RegistrationServiceLive.layer,
    app
  ) @@ TestAspect.withLiveClock @@ TestAspect.timeout(2.minutes)
