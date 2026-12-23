package dev.cheleb.angband.web.fake

import zio.*
import zio.test.*

object ScenarioSpec extends ZIOSpecDefault:

  def spec = suite("Scenario")(
    test("is chosen by its name, or says what the names are") {
      assertTrue(
        Scenario.named("busy") == Right(Scenario.Busy),
        Scenario.named("crowded") == Left("one of empty, default, busy, not crowded")
      )
    },
    test("comes back with a reset, and stays the one a reset without a name brings") {
      for
        fake    <- ZIO.service[FakeAngbandApi]
        _       <- fake.reset(Some(Scenario.Busy))
        busy    <- fake.users
        _       <- fake.reset(Some(Scenario.Empty))
        empty   <- fake.users
        again   <- fake.reset(None)
        _       <- fake.reset(Some(Scenario.Default))
        default <- fake.users
      yield assertTrue(
        busy.size == 8,
        busy.count(_.state == "pending") == 2,
        empty.map(_.github) == List("alice"),
        again == Scenario.Empty,
        default.map(_.github) == List("alice", "bob", "carol")
      )
    }
  ).provideLayer(FakeAngbandApi.layer("http://localhost:5173/login/callback"))
