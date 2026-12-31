package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, Forms, HarnessLogo, UserPages}
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.run.{Run, RunOwner}
import dev.cheleb.ziotapir.*
import frontroute.BrowserNavigation
import zio.*

/**
 * One run, and what it writes.
 */
object RunPage:

  def apply(owner: RunOwner, name: String): HtmlElement =
    div(
      cls := "agents-page",
      p(a(href := s"/${owner.path}", RunParts.title(owner))),
      h1(name),
      child <-- RunParts.forReaders(owner)(run(owner, name))
    )

  private def run(owner: RunOwner, name: String): HtmlElement =
    val found = Var(Option.empty[Run])
    val error = Var(Option.empty[String])
    div(
      UserPages.readAgain(RunEndpoint.one(owner)(name), found.writer.contramapSome, error.writer),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.map(_.map(facts)),
      // Not the organization's. And not again each time the run is read: they may be answering.
      child.maybe <-- found.signal
        .map(_.filter(_ => owner == RunOwner.Me).map(r => (isGoing(r), r.trigger.isDefined)))
        .distinct
        .map(_.map((going, triggered) => stop(name, going, triggered))),
      // Only once there is such a run.
      child.maybe <-- found.signal.map(_.isDefined).distinct.map(Option.when(_)(Output(owner, name)))
    )

  private def isGoing(run: Run): Boolean = run.state == "pending" || run.state == "running"

  /**
   * angband-controller reports a run's end on its issue from the run itself: it
   * finds nothing to report for one that was taken away.
   */
  private def stop(name: String, going: Boolean, triggered: Boolean): HtmlElement =
    val error  = Var(Option.empty[String])
    val verb   = if going then "Stop" else "Remove"
    val answer = ActionButton(
      RunEndpoint.stop(name) *> ZIO.succeed(BrowserNavigation.pushState(url = s"/${RunOwner.Me.path}")),
      error.writer
    )(cls := "scene-button", s"$verb it")
    val lost =
      if going then "Its output and its workspace go with it, and the work it hasn't pushed."
      else "Its output goes with it."
    sectionTag(
      cls := "agent-actions",
      Forms.asking(s"$verb this run", error.writer)(
        p(lost),
        Option
          .when(going && triggered)(
            p("Its issue keeps the label ", code("angband:running"), ": take it off on GitHub.")
          )
          .getOrElse(emptyNode)
      )(answer),
      ActionButton.errorText(error.signal)
    )

  private def facts(run: Run): HtmlElement =
    dl(
      cls := "agent-sheet",
      UserPages.field("State", span(RunParts.state(run), run.reason.map(r => s" $r"))),
      UserPages.field("Repository", UserPages.repository(run.repository)),
      run.harness.map(h => UserPages.field("Harness", HarnessLogo.named(h))),
      RunParts.issue(run).map(UserPages.field("Started by", _)),
      UserPages.field("Started", span(RunParts.when(run))),
      Option.when(run.durationSeconds.nonEmpty)(
        UserPages.field(if run.over then "Lasted" else "So far", span(RunParts.lasted(run)))
      )
    )
