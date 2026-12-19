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
    .description("Those saved here, and those in the cluster")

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
    .description("Save a profile. Nothing is in the cluster yet")

  val change: PublicEndpoint[(String, ProfileSettings), Throwable, Unit, Any] = one
    .name("change")
    .put
    .in(jsonBody[ProfileSettings])
    .description("Save other settings. What is applied keeps its own until applied again")

  val applyIt: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("apply")
    .post
    .in("apply")
    .description("Make it in the cluster, or replace it there with what is saved")

  val remove: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("remove")
    .post
    .in("remove")
    .description("Take it out of the cluster. What is saved stays")

  val forget: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("forget")
    .delete
    .description("Forget what is saved. Only once it's out of the cluster")
