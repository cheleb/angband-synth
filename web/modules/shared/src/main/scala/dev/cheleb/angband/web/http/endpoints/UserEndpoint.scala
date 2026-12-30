package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.admin.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

import java.util.UUID

/**
 * Angband's users, for its admins: angband-api refuses anyone else.
 */
object UserEndpoint extends BaseEndpoint:

  private val users = baseEndpoint.tag("users").in(Pages.users)

  val list: PublicEndpoint[Unit, Throwable, List[Member], Any] = users
    .name("users")
    .get
    .out(jsonBody[List[Member]])
    .description("Every user, the pending ones first (an admin's)")

  val change: PublicEndpoint[(UUID, MemberChange), Throwable, Member, Any] = users
    .name("change a user")
    .put
    .in(path[UUID]("id"))
    .in(
      jsonBody[MemberChange].validate(
        Validator.custom(c => ValidationResult.validWhen(MemberChange.states(c.state)), Some("active or suspended"))
      )
    )
    .out(jsonBody[Member])
    .description("Approve a user, suspend one, or let one back in (an admin's)")

  val federated: PublicEndpoint[(UUID, String, FederatedChange), Throwable, Member, Any] = users
    .name("grant the organization's Claude and Gemini access")
    .put
    .in(path[UUID]("id") / "federated" / path[String]("owner"))
    .in(jsonBody[FederatedChange])
    .out(jsonBody[Member])
    .description(
      "What the organization's Claude and Gemini access covers for a user in one GitHub organization: agents, runs, both or neither (an admin's)"
    )

  private val organization = path[UUID]("id") / "organizations" / path[String]("owner")

  val grant: PublicEndpoint[(UUID, String), Throwable, Member, Any] = users
    .name("grant an organization")
    .put
    .in(organization)
    .out(jsonBody[Member])
    .description("A GitHub organization a user may work in (an admin's)")

  val revoke: PublicEndpoint[(UUID, String), Throwable, Member, Any] = users
    .name("take an organization back")
    .delete
    .in(organization)
    .out(jsonBody[Member])
    .description(
      "Take a GitHub organization back from a user, with the organization's Claude and Gemini access there (an admin's)"
    )
