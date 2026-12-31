package dev.cheleb.angband.web.agentimage

import dev.cheleb.angband.web.angbandapi
import dev.cheleb.angband.web.angbandapi.AngbandClient
import dev.cheleb.angband.web.domain.errors.{ForbiddenException, InvalidException}
import dev.cheleb.angband.web.http.*
import dev.cheleb.angband.web.http.endpoints.AgentImageEndpoint
import dev.cheleb.angband.web.session.{Accounts, Admins, Failures, SessionService}
import dev.cheleb.ziotapir.server.BaseController
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import zio.*

/**
 * The images agents may run, for the admins (plans/agent-image-list.md, step
 * C). Nothing of them is kept here: angband-api has the list, and decides.
 */
class AgentImageController private (sessions: SessionService, angband: AngbandClient)
    extends BaseController[ZioStreams]:

  // angband-api shows the list to any user, as the profiles; the page is the admins'.
  private val list: ServerEndpoint[Any, Task] = AgentImageEndpoint.list
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      _ =>
        (for
          admin <- Accounts.user(session)
          _     <- Admins.users(angband, admin).someOrFail(ForbiddenException("The images are the admins'"))
          l     <- angband.agentImages(admin.token.value).mapError(Failures.toBrowser)
        yield AgentImages(
          l.images.map(AgentImageController.view),
          l.unlisted.map(u => UnlistedImage(u.image, u.profiles)),
          l.enforced
        )).logged("the agent images")
    )

  private val add: ServerEndpoint[Any, Task] = AgentImageEndpoint.add
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      wanted =>
        (for
          admin <- Accounts.user(session)
          i     <- angband.addAgentImage(admin.token.value, wanted.image.trim).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"agent image ${i.image}: added, by ${admin.id}")
        yield AgentImageController.view(i)).logged("adding an agent image")
    )

  private val inspect: ServerEndpoint[Any, Task] = AgentImageEndpoint.inspect
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          admin <- Accounts.user(session)
          _     <- AgentImageController.known(name)
          i     <- angband.inspectAgentImage(admin.token.value, name).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"agent image ${i.image}: inspected again, by ${admin.id}")
        yield AgentImageController.view(i)).logged("inspecting an agent image")
    )

  private val remove: ServerEndpoint[Any, Task] = AgentImageEndpoint.remove
    .withSession(sessions)
    .serverLogicRecoverErrors(session =>
      name =>
        (for
          admin <- Accounts.user(session)
          _     <- AgentImageController.known(name)
          _     <- angband.removeAgentImage(admin.token.value, name).mapError(Failures.toBrowser)
          _     <- ZIO.logInfo(s"agent image $name: removed, by ${admin.id}")
        yield ()).logged("removing an agent image")
    )

  override val routes: List[ServerEndpoint[Any, Task]] = List(list, add, inspect, remove)

object AgentImageController:

  private def known(name: String): Task[Unit] =
    ZIO.unless(AgentImage.name.matches(name))(ZIO.fail(InvalidException("not a name of the images' list"))).unit

  private def view(i: angbandapi.AgentImage): AgentImage =
    AgentImage(
      i.name,
      i.image,
      i.managed,
      i.state,
      i.detail,
      i.contract,
      i.harnesses.getOrElse(Nil),
      i.digest,
      i.inspectedAt,
      i.profiles
    )

  def makeZIO: URIO[SessionService & AngbandClient, AgentImageController] =
    for
      sessions <- ZIO.service[SessionService]
      angband  <- ZIO.service[AngbandClient]
    yield AgentImageController(sessions, angband)
