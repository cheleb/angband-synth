package dev.cheleb.angband.web.organizationrequest

import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.backend.magnum.OrganizationRequestMagnumAdapter
import dev.cheleb.angband.web.config.DatabaseConfig
import dev.cheleb.angband.web.repository.dataSource
import dev.cheleb.angband.web.service.{FlywayService, FlywayServiceLive}
import zio.*
import zio.test.*

/**
 * On a real PostgreSQL, like `OnboardingMagnumAdapterSpec`.
 */
object OrganizationRequestMagnumAdapterSpec extends ZIOSpecDefault:

  private val url    = sys.env.get("TEST_DATABASE_URL")
  private val config = ZLayer.succeed(DatabaseConfig(url.getOrElse(""), "docker", "docker", 2))

  private val onDatabase = suite("on PostgreSQL")(OrganizationRequestPortContract.tests*).provideShared(
    config >+> FlywayServiceLive.layer.tap(_.get[FlywayService].runMigrations()) >+> dataSource,
    Slf4jMagnumLogger.live(),
    OrganizationRequestMagnumAdapter.layer
  ) @@ TestAspect.withLiveRandom @@ (if url.isDefined then TestAspect.identity else TestAspect.ignore)

  def spec = suite("organization requests")(
    test("CI has a database: these tests aren't skipped there")(assertTrue(url.isDefined || !sys.env.contains("CI"))),
    onDatabase
  )
