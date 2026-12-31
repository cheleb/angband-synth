package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, HarnessLogo, Session, UserPages}
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.run.{Run, RunOwner}
import dev.cheleb.ziotapir.*

/**
 * The user's runs, or the organization's, the newest first.
 */
object RunsPage:

  def apply(owner: RunOwner): HtmlElement =
    div(
      cls := "agents-page",
      h1(RunParts.title(owner)),
      child.maybe <-- Session.account.map(_.exists(_.admin)).distinct.map(Option.when(_)(theOthers(owner))),
      child <-- RunParts.forReaders(owner)(runs(owner))
    )

  /**
   * An admin has two lists.
   */
  private def theOthers(owner: RunOwner): HtmlElement =
    val other = owner match
      case RunOwner.Me           => RunOwner.Organization
      case RunOwner.Organization => RunOwner.Me
    p(a(href := s"/${other.path}", RunParts.title(other)))

  private def empty(owner: RunOwner): HtmlElement = owner match
    case RunOwner.Me =>
      p(
        "You have no run. Putting a declared repository's label on an issue, on GitHub, starts one. ",
        "It's here if the label runs as you; those a label starts for the organization are for Angband's admins."
      )
    case RunOwner.Organization =>
      p("There is no run of the organization's. A label starts one when its trigger runs as ", code("federated"), ".")

  private def runs(owner: RunOwner): HtmlElement =
    val found = Var(Option.empty[List[Run]])
    val error = Var(Option.empty[String])
    div(
      UserPages
        .readAgain(
          RunEndpoint.list(owner)(()),
          found.writer.contramap[List[Run]](all => Some(all.reverse)),
          error.writer
        ),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal
        .combineWith(error.signal)
        .map {
          case (None, None)      => Some(p("Asking for the runs"))
          case (Some(Nil), None) => Some(empty(owner))
          case _                 => None
        },
      ul(children <-- found.signal.map(_.getOrElse(Nil)).split(_.name)((name, _, run) => item(owner, name, run)))
    )

  private def item(owner: RunOwner, name: String, run: Signal[Run]): HtmlElement =
    li(
      div(
        cls := "agent-head",
        child.maybe <-- run.map(_.harness).distinct.map(_.flatMap(HarnessLogo(_))),
        h2(a(href := RunParts.address(owner, name), name)),
        child <-- run.map(RunParts.state)
      ),
      p(
        cls := "agent-facts",
        child <-- run.map(r => UserPages.repository(r.repository)),
        child.maybe <-- run.map(_.harness.map(h => span(s" · $h"))),
        child.maybe <-- run.map(r => RunParts.issue(r).map(span(" · ", _))),
        child.text <-- run.map(r =>
          (RunParts.when(r) :: List(RunParts.lasted(r)).filter(_.nonEmpty)).mkString(" · ", " · ", "")
        )
      ),
      child.maybe <-- run.map(_.reason.map(p(cls := "agent-detail", _)))
    )
