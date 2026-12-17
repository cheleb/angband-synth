package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.onboarding.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

import java.util.UUID

object RepositoryEndpoint extends BaseEndpoint:

  private val repositories = baseEndpoint.tag("repositories").in(Pages.repositories)
  private val one          = repositories.in(path[UUID]("id"))

  val list: PublicEndpoint[Unit, Throwable, List[Repository], Any] = repositories
    .name("repositories")
    .get
    .out(jsonBody[List[Repository]])
    .description("What the user onboarded, and what is up; everyone's for an admin")

  val add: PublicEndpoint[NewRepository, Throwable, Unit, Any] = repositories
    .name("add")
    .post
    .in(jsonBody[NewRepository])
    .description("Save a repository. Nothing runs yet")

  val change: PublicEndpoint[(UUID, Settings), Throwable, Unit, Any] = one
    .name("change")
    .put
    .in(jsonBody[Settings])
    .description("Save other settings. What is up keeps its own until they are applied")

  val up: PublicEndpoint[UUID, Throwable, Unit, Any] = one
    .name("up")
    .post
    .in("up")
    .description("Put it up, or apply what is saved to what is up")

  val down: PublicEndpoint[UUID, Throwable, Unit, Any] = one
    .name("down")
    .post
    .in("down")
    .description("Its labels start nothing any more. What is saved stays")

  val forget: PublicEndpoint[UUID, Throwable, Unit, Any] = one
    .name("forget")
    .delete
    .description("Forget what is saved. Only once it's down")

  val profiles: PublicEndpoint[Unit, Throwable, List[String], Any] = baseEndpoint
    .tag("repositories")
    .name("profiles")
    .get
    .in("profiles")
    .out(jsonBody[List[String]])
    .description("The profiles' names")
