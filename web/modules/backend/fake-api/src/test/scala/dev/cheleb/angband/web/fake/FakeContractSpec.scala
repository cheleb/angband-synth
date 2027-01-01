package dev.cheleb.angband.web.fake

import dev.cheleb.angband.web.angbandapi.AngbandApi
import io.swagger.v3.parser.OpenAPIV3Parser
import sttp.tapir.AnyEndpoint
import zio.*
import zio.http.Method
import zio.test.*

import scala.jdk.CollectionConverters.*

/**
 * The fake stays angband-api's stand-in (plans/web-standalone.md, step D): it
 * answers every endpoint the web UI calls (`AngbandApi.all`, which
 * AngbandApiContractSpec checks against the contract), and a new operation in
 * the contract fails here until it's one of ours, answered by the fake, or one
 * the web UI doesn't call. What it answers is checked as it goes
 * (`ContractCheck`), in every spec that uses it.
 */
object FakeContractSpec extends ZIOSpecDefault:

  private def key(method: String, path: String) = s"${method.toUpperCase} ${path.replaceAll("\\{[^}]*\\}", "{}")}"

  private def key(e: AnyEndpoint): String = key(e.method.fold("?")(_.method), e.showPathTemplate(showQueryParam = None))

  private val contract: Set[String] =
    OpenAPIV3Parser()
      .readContents(ContractCheck.contract, null, null)
      .getOpenAPI
      .getPaths
      .asScala
      .toSet
      .flatMap((path, item) => item.readOperationsMap.asScala.keySet.map(method => key(method.toString, path)))

  /**
   * The contract's operations the web UI doesn't call: the command line's
   * login, signing up (the web UI's own registrations do), turning a sign-up
   * down, checking an agent, and an organization's owner onboarding it, until
   * its pages are made (plans/organization-requests.md, step C).
   */
  private val unused = Set(
    "POST /login/device",
    "POST /login/device/token",
    "POST /signup",
    "DELETE /users/{}",
    "GET /agents/{}/check",
    "GET /me/onboardings",
    "PUT /organizations/{}/approval",
    "POST /organizations/{}/ownership",
    "POST /organizations/{}/ownership/answer"
  )

  private val json    = Some("application/json")
  private val problem = Some("application/problem+json")

  def spec = suite("The fake and angband-api's contract")(
    test("it answers every endpoint the web UI calls") {
      ZIO.serviceWith[FakeAngbandApi](fake =>
        assertTrue(AngbandApi.all.map(key).toSet -- fake.served.map(key).toSet == Set.empty[String])
      )
    },
    test("the contract's operations are ours, or the web UI doesn't call them") {
      assertTrue(contract -- AngbandApi.all.map(key) == unused)
    },
    test("an answer without what the contract requires is caught") {
      val missing = ContractCheck.problems(Method.GET, "/v1/info", 200, json, """{"version":"1"}""")
      assertTrue(
        missing.exists(_.contains("'login'")),
        ContractCheck.problems(
          Method.GET,
          "/v1/info",
          200,
          json,
          """{"version":"1","minClientVersions":{},"login":["github-web"]}"""
        ) == Nil
      )
    },
    test("a problem's code must be one the contract lists, and for its status") {
      def answer(status: Int, code: String) =
        ContractCheck.problems(
          Method.GET,
          "/v1/agents/orca",
          status,
          problem,
          s"""{"title":"$code","status":$status,"code":"$code"}"""
        )
      assertTrue(
        answer(404, "not_found") == Nil,
        answer(404, "conflict") == List(
          "GET /v1/agents/orca 404: code conflict: the contract lists not_found for 404"
        ),
        answer(403, "refused").exists(_.contains("refused")),
        ContractCheck.codesByStatus(403) == Set("forbidden", "not_a_user", "pending_approval", "user_suspended")
      )
    }
  ).provideLayerShared(FakeAngbandApi.layer("http://localhost:5173/login/callback"))
