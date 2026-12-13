package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.BaseEndpoint
import dev.cheleb.angband.web.account.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

object SessionEndpoint extends BaseEndpoint:

  val whoAmI: PublicEndpoint[Unit, Throwable, WhoAmI, Any] = baseEndpoint
    .tag("session")
    .name("whoAmI")
    .get
    .in("session")
    .out(jsonBody[WhoAmI])
    .description("Who is signed in, if anyone")

  val login: PublicEndpoint[LoginRequest, Throwable, LoginStarted, Any] = baseEndpoint
    .tag("session")
    .name("login")
    .post
    .in("login")
    .in(jsonBody[LoginRequest])
    .out(jsonBody[LoginStarted])
    .description("Start logging in with GitHub, which sends the browser back to /login/callback")

  val logout: PublicEndpoint[Unit, Throwable, Unit, Any] = baseEndpoint
    .tag("session")
    .name("logout")
    .post
    .in("logout")
    .description("End the session")
