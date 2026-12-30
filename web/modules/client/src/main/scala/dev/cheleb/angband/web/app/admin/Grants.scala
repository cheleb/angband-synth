package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.admin.*
import dev.cheleb.angband.web.app.{ActionButton, Forms}
import dev.cheleb.angband.web.http.endpoints.UserEndpoint
import dev.cheleb.ziotapir.*
import zio.*

/**
 * One person in one GitHub organization: that they work there, and what its
 * Claude and Gemini access covers for them (one grant for both, each only where
 * it's linked). A row of `PeoplePage`, named by the organization, and of
 * `OrganizationPage`, named by the person.
 */
object Grants:

  def row(member: Member, owner: String, load: RIO[BackendClient, Unit])(name: Modifier[HtmlElement]*): HtmlElement =
    val error  = Var(Option.empty[String])
    val now    = member.access(owner)
    val access = Access(now)
    li(
      cls := "grant",
      div(cls  := "grant-name", name),
      span(cls := "grant-access", now.covers.fold("own subscription or key")(c => s"the organization's: $c")),
      Forms.asking("Change", error.writer)(
        p(strong(member.github), s" in $owner: whose Claude and Gemini access is used, where it's linked?"),
        access.boxes
      )(ActionButton(access.put(member, owner) *> load, error.writer)(cls := "scene-button", "Save")),
      Forms.asking("Take back", error.writer)(
        p(
          strong(member.github),
          s" no longer works in $owner, and loses the organization's Claude and Gemini access there at once."
        )
      )(
        ActionButton(UserEndpoint.revoke((member.id, owner)) *> load, error.writer)(
          cls := "scene-button",
          s"Take back $owner from ${member.github}"
        )
      ),
      ActionButton.errorText(error.signal)
    )

  /**
   * What the organization's access is to cover: neither box, and they use their
   * own subscription or key.
   */
  final class Access(from: Federated):
    private val agents = Var(from.agents)
    private val runs   = Var(from.runs)

    def boxes: HtmlElement =
      div(
        cls := "grant-boxes",
        box("The organization's, for their agents", agents),
        box("The organization's, for the runs their labels start", runs),
        p(cls := "request-when", "Neither: their own subscription or key.")
      )

    def put(member: Member, owner: String): RIO[BackendClient, Unit] =
      ZIO.suspendSucceed {
        UserEndpoint.federated((member.id, owner, FederatedChange(agents.now(), runs.now()))).unit
      }

    def any: Boolean = agents.now() || runs.now()

    private def box(text: String, on: Var[Boolean]) =
      label(
        cls := "repository-field profile-check",
        input(typ := "checkbox", checked <-- on.signal, onInput.mapToChecked --> on.writer),
        span(text)
      )
