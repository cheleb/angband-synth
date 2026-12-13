package com.example.maironconsole.user

import com.example.maironconsole.BaseEndpoint
import com.example.maironconsole.auth.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

object UserEndpoint extends BaseEndpoint:

  val create: PublicEndpoint[Signup, Throwable, UserView, Any] = baseEndpoint
    .tag("user")
    .name("signup")
    .post
    .in("users")
    .in(
      jsonBody[Signup]
        .description("User to create")
        .example(Signup("John", "Doe", "john.doe@example.com", Password("changeme"), Password("changeme")))
    )
    .out(jsonBody[UserView])
    .description("Create a user")

  val login: PublicEndpoint[LoginPassword, Throwable, UserToken, Any] = baseEndpoint
    .tag("user")
    .name("login")
    .post
    .in("login")
    .in(jsonBody[LoginPassword])
    .out(jsonBody[UserToken])
    .description("Log in, returns a JWT")

  val profile: Endpoint[String, Unit, Throwable, UserView, Any] = baseSecuredEndpoint
    .tag("user")
    .name("profile")
    .get
    .in("profile")
    .out(jsonBody[UserView])
    .description("Profile of the authenticated user")
