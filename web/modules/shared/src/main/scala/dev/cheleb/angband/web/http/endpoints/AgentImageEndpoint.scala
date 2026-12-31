package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.agentimage.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

/**
 * The images agents may run, for the admins (plans/agent-image-list.md, step
 * C): Angband inspects each for its harnesses. angband-api decides.
 */
object AgentImageEndpoint extends BaseEndpoint:

  private val images = baseEndpoint.tag("images").in(Pages.agentImages)
  private val one    = images.in(path[String]("name"))

  val list: PublicEndpoint[Unit, Throwable, AgentImages, Any] = images
    .name("agent images")
    .get
    .out(jsonBody[AgentImages])
    .description("The images agents may run, and those profiles name that aren't among them (an admin's)")

  val add: PublicEndpoint[NewAgentImage, Throwable, AgentImage, Any] = images
    .name("add an agent image")
    .post
    .in(
      jsonBody[NewAgentImage].validate(
        Validator.custom(
          n => ValidationResult.validWhen(n.image.trim.nonEmpty && n.image.length <= AgentImage.maxLength),
          Some("an image's name")
        )
      )
    )
    .out(jsonBody[AgentImage])
    .description("Add one, by the name `docker pull` takes: it's inspected before agents may run it (an admin's)")

  val inspect: PublicEndpoint[String, Throwable, AgentImage, Any] = one
    .name("inspect an agent image again")
    .post
    .in("inspect")
    .out(jsonBody[AgentImage])
    .description("Look inside it again: its tag may name another image since (an admin's)")

  val remove: PublicEndpoint[String, Throwable, Unit, Any] = one
    .name("remove an agent image")
    .delete
    .description("Remove one added here, that no profile names (an admin's)")
