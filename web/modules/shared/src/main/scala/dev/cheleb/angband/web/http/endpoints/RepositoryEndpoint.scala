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
    .description("What waits, and what is up: the user's, or everyone's for an admin")

  val add: PublicEndpoint[NewRepository, Throwable, Unit, Any] = repositories
    .name("add")
    .post
    .in(jsonBody[NewRepository])
    .description("Save a repository, or changes to one that is up. Nothing runs yet")

  val change: PublicEndpoint[(UUID, Settings), Throwable, Unit, Any] = one
    .name("change")
    .put
    .in(jsonBody[Settings])
    .description("Save other settings for what waits. What is up keeps its own until they are applied")

  val up: PublicEndpoint[(UUID, Option[Settings]), Throwable, Unit, Any] = one
    .name("up")
    .post
    .in("up")
    .in(jsonBody[Option[Settings]])
    .description(
      "Put it up, or apply what waits to what is up; then nothing waits any more. When what is up changed since they " +
        "began, only with what it is now in the body: they saw it"
    )

  /**
   * By its name: `{owner}/{name}` in the path would hide a repository named as
   * another route's word (docs/learnings.md, 100).
   */
  val down: PublicEndpoint[LiveRepository, Throwable, Unit, Any] = repositories
    .name("down")
    .post
    .in("down")
    .in(jsonBody[LiveRepository])
    .description("Its labels start nothing any more. Its settings are saved here, unless changes to it wait already")

  val forget: PublicEndpoint[UUID, Throwable, Unit, Any] = one
    .name("forget")
    .delete
    .description("Forget what waits. What is up stays as it is")

  val owners: PublicEndpoint[Unit, Throwable, Owners, Any] = baseEndpoint
    .tag("repositories")
    .name("owners")
    .get
    .in("owners")
    .out(jsonBody[Owners])
    .description("The GitHub organizations a repository may be in, for its settings or an agent")

  /**
   * By query, as `down`'s name is in its body: what someone types isn't a path.
   */
  val ofOwner: PublicEndpoint[String, Throwable, List[String], Any] = baseEndpoint
    .tag("repositories")
    .name("of an organization")
    .get
    .in("owners" / "repositories")
    .in(query[String]("owner"))
    .out(jsonBody[List[String]])
    .description("The names of the repositories Angband reaches in an organization")

  val access: PublicEndpoint[(String, RepositoryUse, Option[String]), Throwable, LiveRepository, Any] = baseEndpoint
    .tag("repositories")
    .name("access")
    .get
    .in("owners" / "access")
    .in(query[String]("repository"))
    .in(query[RepositoryUse]("use"))
    .in(query[Option[String]]("profile"))
    .out(jsonBody[LiveRepository])
    .description(
      "Whether the user may use a repository (owner/name): as GitHub spells it, or what starting an agent there, or " +
        "putting it up, would answer"
    )

  val profiles: PublicEndpoint[Unit, Throwable, List[String], Any] = baseEndpoint
    .tag("repositories")
    .name("profiles")
    .get
    .in("profiles")
    .out(jsonBody[List[String]])
    .description("The profiles' names")
