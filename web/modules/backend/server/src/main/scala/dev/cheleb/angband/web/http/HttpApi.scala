package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.admin.{OrganizationController, UserController}
import dev.cheleb.angband.web.agentimage.AgentImageController
import dev.cheleb.angband.web.agent.{AgentController, StartService}
import dev.cheleb.angband.web.agentprofile.{AgentProfileController, AgentProfileService}
import dev.cheleb.angband.web.angbandapi.AngbandClient
import dev.cheleb.angband.web.health.HealthController
import dev.cheleb.angband.web.onboarding.{OnboardingController, OnboardingService}
import dev.cheleb.angband.web.organizationrequest.{OrganizationRequestController, OrganizationRequestService}
import dev.cheleb.angband.web.personal.PersonalController
import dev.cheleb.angband.web.registration.*
import dev.cheleb.angband.web.run.RunController
import dev.cheleb.angband.web.session.*
import dev.cheleb.ziotapir.server.*
import sttp.capabilities.zio.ZioStreams
import zio.*

type Deps = SessionService & RegistrationService & OnboardingService & AgentProfileService & StartService &
  OrganizationRequestService & AngbandClient

/**
 * Register new controllers in `makeControllers`. `Server.start` provides what
 * they need, for as long as the server runs.
 */
object HttpApi extends Routes[Deps]:

  type STREAMS = ZioStreams

  protected val makeControllers: ZIO[Deps, Nothing, List[BaseController[ZioStreams]]] =
    for
      health       <- HealthController.makeZIO
      session      <- SessionController.makeZIO
      registration <- RegistrationController.makeZIO
      agents       <- AgentController.makeZIO
      runs         <- RunController.makeZIO
      repositories <- OnboardingController.makeZIO
      personal     <- PersonalController.makeZIO
      users        <- UserController.makeZIO
      profiles     <- AgentProfileController.makeZIO
      orgs         <- OrganizationController.makeZIO
      images       <- AgentImageController.makeZIO
      asked        <- OrganizationRequestController.makeZIO
    yield List(
      health,
      session,
      registration,
      agents,
      runs,
      repositories,
      personal,
      users,
      profiles,
      orgs,
      images,
      asked
    )
