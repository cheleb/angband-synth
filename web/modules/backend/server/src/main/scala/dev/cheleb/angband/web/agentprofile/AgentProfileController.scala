package dev.cheleb.angband.web.agentprofile

import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.AgentProfileEndpoint
import dev.cheleb.angband.web.session.SessionService
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

class AgentProfileController private (sessions: SessionService, profiles: AgentProfileService)
    extends BaseController[ZioStreams]:

  private val list: ServerEndpoint[Any, Task] = AgentProfileEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => profiles.list(session).logged("profiles"))

  private val boundary: ServerEndpoint[Any, Task] = AgentProfileEndpoint.boundary
    .withSession(sessions)
    .serverLogicRecoverErrors(session => _ => profiles.boundary(session).logged("providers"))

  private val save: ServerEndpoint[Any, Task] = AgentProfileEndpoint.save
    .withSession(sessions)
    .serverLogicRecoverErrors(session => p => profiles.save(session, p).logged("saving a profile"))

  private val change: ServerEndpoint[Any, Task] = AgentProfileEndpoint.change
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, s) => profiles.change(session, name, s).logged(s"changing profile $name")
    )

  private val applyIt: ServerEndpoint[Any, Task] = AgentProfileEndpoint.applyIt
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      (name, seen) => profiles.applyIt(session, name, seen).logged(s"applying profile $name")
    )

  private val remove: ServerEndpoint[Any, Task] = AgentProfileEndpoint.remove
    .withSession(sessions)
    .serverLogicRecoverErrors(session => name => profiles.remove(session, name).logged(s"removing profile $name"))

  private val forget: ServerEndpoint[Any, Task] = AgentProfileEndpoint.forget
    .withSession(sessions)
    .serverLogicRecoverErrors(session => name => profiles.forget(session, name).logged(s"forgetting profile $name"))

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, boundary, save, change, applyIt, remove, forget)

object AgentProfileController:
  def makeZIO: URIO[SessionService & AgentProfileService, AgentProfileController] =
    for
      sessions <- ZIO.service[SessionService]
      profiles <- ZIO.service[AgentProfileService]
    yield AgentProfileController(sessions, profiles)
