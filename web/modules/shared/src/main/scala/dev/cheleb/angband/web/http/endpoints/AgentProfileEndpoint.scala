package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.agentprofile.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

/**
 * The admins' profiles (step 12c): saved here first, then applied or removed in
 * the cluster through angband-api. Admins only: angband-api decides.
 */
object AgentProfileEndpoint extends BaseEndpoint:

  private val profiles = baseEndpoint.tag("profiles").in(Pages.agentProfiles)
  private val one      = profiles.in(path[String]("name"))

  val list: PublicEndpoint[Unit, Throwable, List[AgentProfile], Any] = profiles
    .name("agent-profiles")
    .get
    .out(jsonBody[List[AgentProfile]])
    .description("What waits here, and what is in the cluster")

  val boundary: PublicEndpoint[Unit, Throwable, Boundary, Any] = baseEndpoint
    .tag("profiles")
    .name("providers")
    .get
    .in("providers")
    .out(jsonBody[Boundary])
    .description("What a profile may choose from")

  val save: PublicEndpoint[NewAgentProfile, Throwable, Unit, Any] = profiles
    .name("save")
    .post
    .in(jsonBody[NewAgentProfile])
    .description("Save a profile, or changes to an applied one. The cluster has nothing of it yet")

  val change: PublicEndpoint[(String, ProfileSettings), Throwable, Unit, Any] = one
    .name("change")
    .put
    .in(jsonBody[ProfileSettings])
    .description("Save other settings for what waits. What is applied keeps its own until then")

  val applyIt: PublicEndpoint[(String, Option[ProfileSettings]), Throwable, Unit, Any] = one
    .name("apply")
    .post
    .in("apply")
    .in(jsonBody[Option[ProfileSettings]])
    .description(
      "Make it in the cluster, or replace it there, with what waits; then nothing waits any more. When what is applied " +
        "changed since they began, only with what it is now in the body: they saw it"
    )

  val remove: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("remove")
    .post
    .in("remove")
    .description("Take it out of the cluster. Its settings are saved here, unless changes to it wait already")

  val forget: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("forget")
    .delete
    .description("Forget what waits. What is applied stays as it is")
