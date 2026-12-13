package dev.cheleb.angband.web.registration

import com.augustnagro.magnum.ziomagnum.Slf4jMagnumLogger
import dev.cheleb.angband.web.backend.magnum.RegistrationMagnumAdapter
import dev.cheleb.angband.web.config.DatabaseConfig
import dev.cheleb.angband.web.domain.registration.*
import dev.cheleb.angband.web.repository.dataSource
import dev.cheleb.angband.web.service.{FlywayService, FlywayServiceLive}
import zio.*
import zio.test.*

import java.time.OffsetDateTime
import java.time.ZoneOffset.UTC

/**
 * The migrations and the adapter, on a real PostgreSQL: TEST_DATABASE_URL, with
 * the user and password of docker-compose.yml (`make web-db`).
 */
object RegistrationMagnumAdapterSpec extends ZIOSpecDefault:

  private val url    = sys.env.get("TEST_DATABASE_URL")
  private val config = ZLayer.succeed(DatabaseConfig(url.getOrElse(""), "docker", "docker", 2))

  private def registration(githubId: Long) =
    Registration(
      githubId,
      "ada",
      Some("hello"),
      RegistrationState.Waiting,
      OffsetDateTime.of(2026, 12, 13, 10, 0, 0, 0, UTC)
    )

  private val onDatabase = suite("on PostgreSQL")(
    test("finds what it added, and nothing else") {
      for
        id    <- Random.nextLongBounded(Long.MaxValue)
        _     <- ZIO.serviceWithZIO[RegistrationPort](_.add(registration(id)))
        found <- ZIO.serviceWithZIO[RegistrationPort](_.find(id))
        other <- ZIO.serviceWithZIO[RegistrationPort](_.find(-1))
      yield assertTrue(
        found.map(r => r.copy(requestedAt = r.requestedAt.withOffsetSameInstant(UTC))) == Some(registration(id)),
        other.isEmpty
      )
    },
    test("an account registers once") {
      for
        id     <- Random.nextLongBounded(Long.MaxValue)
        _      <- ZIO.serviceWithZIO[RegistrationPort](_.add(registration(id)))
        second <- ZIO.serviceWithZIO[RegistrationPort](_.add(registration(id))).either
      yield assertTrue(second.isLeft)
    },
    test("a decision needs who took it, and when") {
      for
        id      <- Random.nextLongBounded(Long.MaxValue)
        refused <- ZIO
                     .serviceWithZIO[RegistrationPort](_.add(registration(id).copy(state = RegistrationState.Refused)))
                     .either
      yield assertTrue(refused.isLeft)
    }
  ).provideShared(
    config >+> FlywayServiceLive.layer.tap(_.get[FlywayService].runMigrations()) >+> dataSource,
    Slf4jMagnumLogger.live(),
    RegistrationMagnumAdapter.layer
  ) @@ TestAspect.withLiveRandom @@ (if url.isDefined then TestAspect.identity else TestAspect.ignore)

  def spec = suite("registrations")(
    test("CI has a database: these tests aren't skipped there")(assertTrue(url.isDefined || !sys.env.contains("CI"))),
    onDatabase
  )
