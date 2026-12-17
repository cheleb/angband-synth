package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{Session, UserPages}
import dev.cheleb.angband.web.run.{Run, RunOwner}

import scala.scalajs.js

/**
 * What the runs' list and a run's page share.
 */
object RunParts:

  def address(owner: RunOwner, run: String): String = s"/${owner.path}/$run"

  def title(owner: RunOwner): String = owner match
    case RunOwner.Me           => "Your runs"
    case RunOwner.Organization => "The organization's runs"

  /**
   * The organization's are for admins only. The server refuses anyone else.
   */
  def forReaders(owner: RunOwner)(content: => HtmlElement): Signal[HtmlElement] = owner match
    case RunOwner.Me           => UserPages.forUsers(content)
    case RunOwner.Organization =>
      UserPages.forUsers(
        div(
          child <-- Session.account
            .map(_.exists(_.admin))
            .distinct
            .map(if _ then content else p("This page is for Angband's admins."))
        )
      )

  def state(run: Run): HtmlElement =
    run.state match
      case "succeeded"        => UserPages.chip("good", "succeeded")
      case "deadlineExceeded" => UserPages.chip("bad", "out of time")
      case "failed"           => UserPages.chip("bad", run.exitCode.fold("failed")(code => s"failed, exit $code"))
      case other              => UserPages.chip("busy", other)

  def when(run: Run): String =
    run.startedAt.fold("Not started")(at => new js.Date(at.toInstant.toEpochMilli.toDouble).toLocaleString())

  def lasted(run: Run): String =
    run.durationSeconds.fold("")(seconds =>
      if seconds < 60 then s"$seconds s"
      else if seconds < 3600 then s"${seconds / 60} min ${seconds % 60} s"
      else s"${seconds / 3600} h ${seconds % 3600 / 60} min"
    )

  /**
   * The issue whose label started it.
   */
  def issue(run: Run): Option[HtmlElement] = run.trigger.map(t =>
    span(
      UserPages.outside(s"https://github.com/${run.repository}/issues/${t.issue}", s"issue ${t.issue}"),
      s", ${t.label}"
    )
  )
