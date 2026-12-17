package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.app.{ActionButton, UserPages}
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.run.Run
import dev.cheleb.ziotapir.*

/**
 * One run, and what it writes.
 */
object RunPage:

  def apply(name: String): HtmlElement =
    div(
      cls := "agents-page",
      p(a(href := s"/${Pages.runs}", "Your runs")),
      h1(name),
      child <-- UserPages.forUsers(run(name))
    )

  private def run(name: String): HtmlElement =
    val found = Var(Option.empty[Run])
    val error = Var(Option.empty[String])
    div(
      UserPages.readAgain(RunEndpoint.one(name), found.writer.contramapSome, error.writer),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map(_.map(facts)),
      // Only once there is such a run.
      child.maybe <-- found.signal.map(_.isDefined).distinct.map(Option.when(_)(Output(name)))
    )

  private def facts(run: Run): HtmlElement =
    dl(
      cls := "agent-sheet",
      UserPages.field("State", span(RunParts.state(run), run.reason.map(r => s" $r"))),
      UserPages.field("Repository", UserPages.repository(run.repository)),
      RunParts.issue(run).map(UserPages.field("Started by", _)),
      UserPages.field("Started", span(RunParts.when(run))),
      Option.when(run.durationSeconds.nonEmpty)(
        UserPages.field(if run.over then "Lasted" else "So far", span(RunParts.lasted(run)))
      )
    )
