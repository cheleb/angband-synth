package dev.cheleb.angband.web.registration

import com.augustnagro.magnum.{SqlLogger, sql}
import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.backend.magnum.RegistrationMagnumAdapter
import dev.cheleb.angband.web.config.DatabaseConfig
import dev.cheleb.angband.web.domain.registration.*
import dev.cheleb.angband.web.repository.dataSource
import dev.cheleb.angband.web.service.{FlywayService, FlywayServiceLive}
import zio.*
import zio.test.*

import javax.sql.DataSource

/**
 * The migrations and the adapter, on a real PostgreSQL: TEST_DATABASE_URL, with
 * the user and password of docker-compose.yml (`make web-db`).
 */
object RegistrationMagnumAdapterSpec extends ZIOSpecDefault:

  private val url    = sys.env.get("TEST_DATABASE_URL")
  private val config = ZLayer.succeed(DatabaseConfig(url.getOrElse(""), "docker", "docker", 2))

  private val onDatabase = suite("on PostgreSQL")(
    RegistrationPortContract.tests :+
      test("a decision needs who took it, and when") {
        for
          id      <- Random.nextLongBetween(1, Long.MaxValue)
          _       <- ZIO.serviceWithZIO[RegistrationPort](_.ask(RegistrationPortContract.registration(id)))
          refused <- ZIO.serviceWithZIO[DataSource] { database =>
                       given DataSource = database
                       given SqlLogger  = SqlLogger.Default
                       sql"UPDATE registrations SET state = 'refused' WHERE github_id = $id".zUpdate.absorb.either
                     }
        yield assertTrue(refused.isLeft)
      }*
  ).provideShared(
    config >+> FlywayServiceLive.layer.tap(_.get[FlywayService].runMigrations()) >+> dataSource,
    Slf4jMagnumLogger.live(),
    RegistrationMagnumAdapter.layer
  ) @@ TestAspect.withLiveRandom @@ (if url.isDefined then TestAspect.identity else TestAspect.ignore)

  def spec = suite("registrations")(
    test("CI has a database: these tests aren't skipped there")(assertTrue(url.isDefined || !sys.env.contains("CI"))),
    onDatabase
  )
