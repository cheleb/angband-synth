package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agentimage.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, HarnessLogo, UserPages}
import dev.cheleb.angband.web.http.endpoints.AgentImageEndpoint
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * The images agents may run, for the admins (plans/agent-image-list.md, step
 * C): an admin gives a name, Angband looks inside for its harnesses, and
 * `ProfilesPage` then offers it to the profiles of those harnesses.
 */
object ImagesPage:

  def apply(): HtmlElement =
    OrganizationsPage.page("Agent images", Pages.agentImages)(content())

  private def content(): HtmlElement =
    val found                            = Var(Option.empty[AgentImages])
    val error                            = Var(Option.empty[String])
    val read                             = AgentImageEndpoint.list(())
    val reload: RIO[BackendClient, Unit] = read.map(all => found.set(Some(all)))
    div(
      onMountCallback(_ =>
        reload.catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure))))).run
      ),
      // An inspection takes seconds, or minutes when the image is to be pulled: looked at again until it's over.
      child.maybe <-- found.signal
        .map(_.exists(_.images.exists(_.state == "inspecting")))
        .distinct
        .map(
          Option.when(_)(
            p(
              cls := "request-when",
              "Angband is looking inside an image…",
              UserPages.readAgain(read, found.writer.contramapSome, error.writer)
            )
          )
        ),
      p(
        cls := "request-when",
        "What agents run. Angband looks inside each image, giving it no secret and no network, for the harnesses it ",
        "has; a profile then chooses among those that have its own, in ",
        a(href := s"/${Pages.agentProfiles}", "Profiles"),
        "."
      ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map(_.fold(Some(p("Asking for the images")))(all => about(all))),
      ul(
        children <-- found.signal
          .map(_.fold(Nil)(_.images))
          .split(_.name)((_, _, one) => li(child <-- one.distinct.map(item(_, reload))))
      ),
      Forms.opening("Add an image")(add(reload))
    )

  /** What the list decides, and the images it lacks. */
  private def about(all: AgentImages): Option[HtmlElement] =
    Some(
      div(
        p(
          cls := "request-when",
          if all.enforced then "Agents start on these images only."
          else "Agents may start on other images too: Angband's configuration doesn't hold them to this list."
        ),
        Option.when(all.unlisted.nonEmpty)(
          div(
            cls := "admin-card needs",
            h2("Named by profiles, and not in the list"),
            ul(
              all.unlisted.map(u =>
                li(
                  code(u.image),
                  s": ${u.profiles.mkString(", ")}. ",
                  if all.enforced then "No agent starts with them." else emptyNode
                )
              )
            )
          )
        ),
        Option.when(all.images.isEmpty)(p(cls := "request-when", "None yet."))
      )
    )

  private def item(i: AgentImage, reload: RIO[BackendClient, Unit]): HtmlElement =
    val error = Var(Option.empty[String])
    div(
      cls := "user-item image-item",
      div(
        cls := "agent-head",
        HarnessLogo.all(i.harnesses),
        h2(i.image),
        UserPages.chip(if i.state == "inspecting" then "busy" else OrganizationsPage.tone(i.state), i.state),
        UserPages.chip("", if i.managed then "added here" else "configured")
      ),
      i.detail.map(d => p(cls := (if i.state == "refused" then "bad-text" else "request-when"), d)),
      dl(
        cls := "agent-facts profile-facts",
        UserPages.field("Harnesses", span(if i.harnesses.isEmpty then "none known" else i.harnesses.mkString(", "))),
        UserPages.field("Profiles", span(if i.profiles.isEmpty then "none" else i.profiles.mkString(", "))),
        i.contract.map(v => UserPages.field("Contract", span(s"version $v"))),
        i.digest.map(d => UserPages.field("Digest", span(title := d, d.take(19)))),
        i.inspectedAt.map(at => UserPages.field("Inspected", span(at.toString)))
      ),
      ActionButton.errorText(error.signal),
      div(
        cls := "request-actions",
        ActionButton(AgentImageEndpoint.inspect(i.name) *> reload, error.writer)(
          cls        := "scene-button secondary",
          aria.label := s"Inspect ${i.image} again",
          disabled   := i.state == "inspecting",
          "Inspect again"
        ),
        Option.when(i.managed && i.profiles.isEmpty)(
          Forms.asking("Remove", error.writer)(
            p(strong(i.image), ": no agent starts on it any more. Those that run it go on.")
          )(
            ActionButton(AgentImageEndpoint.remove(i.name) *> reload, error.writer)(cls := "scene-button", "Remove it")
          )
        )
      )
    )

  private def add(reload: RIO[BackendClient, Unit]): HtmlElement =
    val image = Var("")
    val error = Var(Option.empty[String])
    div(
      cls := "provider-add",
      h2("Add an image"),
      Forms.field(
        "Its name",
        input(
          cls         := "scene-field",
          placeholder := "ghcr.io/acme/angband-agent-claude:v1",
          maxLength   := AgentImage.maxLength,
          controlled(value <-- image.signal, onInput.mapToValue --> image.writer)
        ),
        small("As ", code("docker pull"), " takes it. Angband's configuration says which registries it may come from.")
      ),
      ActionButton.errorText(error.signal),
      child <-- image.signal
        .map(_.trim.nonEmpty)
        .distinct
        .map {
          case false => span(cls := "request-when", "Missing: the image's name.")
          case true  =>
            ActionButton(
              AgentImageEndpoint.add(NewAgentImage(image.now().trim)) *> ZIO.succeed(image.set("")) *> reload,
              error.writer
            )(cls := "scene-button", "Add it")
        }
    )
