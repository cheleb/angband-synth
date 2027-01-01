package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.account.LoginStarted
import dev.cheleb.angband.web.organizationrequest.*
import dev.cheleb.angband.web.registration.Refusal
import sttp.tapir.*
import sttp.tapir.json.zio.*

import java.util.UUID

/**
 * Asking to onboard a GitHub organization, and an admin's answer
 * (plans/organization-requests.md). Once accepted, its person goes on with
 * `OrganizationEndpoint`'s `app` and `installation`.
 */
object OrganizationRequestEndpoint extends BaseEndpoint:

  private val requests = baseEndpoint.tag("organization requests").in("organization-requests")

  val ask: PublicEndpoint[NewOrganizationRequest, Throwable, LoginStarted, Any] = requests
    .name("ask to onboard an organization")
    .post
    .in(jsonBody[NewOrganizationRequest])
    .out(jsonBody[LoginStarted])
    .description("GitHub's page, which asks to read their organizations, then sends the browser to /login/callback")

  val waiting: PublicEndpoint[Unit, Throwable, List[WaitingOrganization], Any] = requests
    .name("the organizations asked for")
    .get
    .out(jsonBody[List[WaitingOrganization]])
    .description("What waits for an admin (an admin's)")

  val accept: PublicEndpoint[UUID, Throwable, Unit, Any] = requests
    .name("accept a request")
    .post
    .in(path[UUID]("id") / "accept")
    .description("For an hour, they may make Angband's App on it; they are granted it too (an admin's)")

  val refuse: PublicEndpoint[(UUID, Refusal), Throwable, Unit, Any] = requests
    .name("refuse a request")
    .post
    .in(path[UUID]("id") / "refuse")
    .in(jsonBody[Refusal])
    .description("They read the reason, and may ask again (an admin's)")

  val forget: PublicEndpoint[UUID, Throwable, Unit, Any] = requests
    .name("forget a request")
    .delete
    .in(path[UUID]("id"))
    .description("Take one's own back, or dismiss its refusal")

  val mine: PublicEndpoint[Unit, Throwable, MyOnboardings, Any] = baseEndpoint
    .tag("organization requests")
    .name("my onboardings")
    .get
    .in(Pages.onboardings)
    .out(jsonBody[MyOnboardings])
    .description("What one asked for, and what an admin accepted them to onboard")

  /**
   * An approval lasts an hour: an admin may accept the same person again.
   */
  val acceptAgain: PublicEndpoint[(String, Onboarder), Throwable, Unit, Any] = baseEndpoint
    .tag("organization requests")
    .name("accept an onboarder again")
    .put
    .in(Pages.organizations / path[String]("owner") / "approval")
    .in(jsonBody[Onboarder])
    .description("Another hour for the organization's onboarder (an admin's)")
