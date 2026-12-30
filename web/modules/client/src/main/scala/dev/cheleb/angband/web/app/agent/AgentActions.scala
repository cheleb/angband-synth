package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agent.{Expiry, Extension}
import dev.cheleb.angband.web.app.{ActionButton, Forms}
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.*
import frontroute.BrowserNavigation
import zio.*

/**
 * A terminal in the agent, extending its grant, and stopping it.
 */
object AgentActions:

  def apply(name: String, harness: Signal[Option[String]], extended: Expiry => Unit): HtmlElement =
    val error = Var(Option.empty[String])
    sectionTag(
      cls := "agent-actions",
      terminals(name, harness),
      extend(name, extended, error),
      stop(name, error),
      ActionButton.errorText(error.signal)
    )

  /**
   * In a tab of its own: closing it ends the command, as closing a terminal
   * does.
   */
  private def terminals(name: String, harness: Signal[Option[String]]): HtmlElement =
    def open(what: String, text: String) =
      a(
        cls    := "scene-button",
        href   := s"/${Pages.terminal}/$name?$what",
        target := "_blank",
        rel    := "noopener",
        text
      )
    div(
      cls := "agent-terminals",
      // The one it runs, and no other: none when nothing recorded it.
      child.maybe <-- harness.map(_.map(h => open(s"harness=$h", s"Open $h"))),
      open("command=bash", "Open a shell")
    )

  private def extend(name: String, extended: Expiry => Unit, error: Var[Option[String]]): HtmlElement =
    val lasting = Var(Durations.usual)
    div(
      cls := "agent-extend",
      Forms.field("Its grant, from now", Durations.choice(lasting)),
      ActionButton(
        AgentEndpoint
          .extend((name, Extension(lasting.now().toInt)))
          .map(extended),
        error.writer
      )(cls := "scene-button", "Extend")
    )

  /**
   * No answer is the default: one of them deletes work.
   */
  private def stop(name: String, error: Var[Option[String]]): HtmlElement =
    def answer(text: String, keepWorkspace: Boolean) =
      ActionButton(
        AgentEndpoint.stop((name, keepWorkspace)) *>
          ZIO.succeed(BrowserNavigation.pushState(url = s"/${Pages.agents}")),
        error.writer
      )(cls := "scene-button secondary", text)
    Forms.asking("Stop", error.writer)(
      p(
        "Its workspace holds the clone, and the work nobody pushed. Kept, the next agent named ",
        strong(name),
        " starts on it. Deleted, that work is lost."
      )
    )(
      answer("Stop, keep the workspace", keepWorkspace = true),
      answer("Stop, delete the workspace", keepWorkspace = false)
    )
