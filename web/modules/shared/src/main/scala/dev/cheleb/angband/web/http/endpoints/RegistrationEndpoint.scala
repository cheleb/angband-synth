package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.account.*
import dev.cheleb.angband.web.registration.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

object RegistrationEndpoint extends BaseEndpoint:

  val ask: PublicEndpoint[JoinRequest, Throwable, Account, Any] = baseEndpoint
    .tag("registration")
    .name("ask")
    .post
    .in("registration")
    .in(jsonBody[JoinRequest])
    .out(jsonBody[Account])
    .description("Ask to join, as the GitHub account that logged in")

  val waiting: PublicEndpoint[Unit, Throwable, List[WaitingPerson], Any] = baseEndpoint
    .tag("registration")
    .name("waiting")
    .get
    .in("registrations")
    .out(jsonBody[List[WaitingPerson]])
    .description("Who is waiting for an admin (an admin's)")

  val approve: PublicEndpoint[Long, Throwable, Unit, Any] = baseEndpoint
    .tag("registration")
    .name("approve")
    .post
    .in("registrations" / path[Long]("githubId") / "approve")
    .description("Make them a user (an admin's)")

  val refuse: PublicEndpoint[(Long, Refusal), Throwable, Unit, Any] = baseEndpoint
    .tag("registration")
    .name("refuse")
    .post
    .in("registrations" / path[Long]("githubId") / "refuse")
    .in(jsonBody[Refusal])
    .description("Don't let them in (an admin's)")
