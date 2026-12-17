package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{ActionButton, UserPages}
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.run.Run
import dev.cheleb.ziotapir.*

/**
 * The user's runs, the newest first.
 */
object RunsPage:

  def apply(): HtmlElement =
    div(cls := "agents-page", h1("Your runs"), child <-- UserPages.forUsers(runs()))

  private def runs(): HtmlElement =
    val found = Var(Option.empty[List[Run]])
    val error = Var(Option.empty[String])
    div(
      UserPages
        .readAgain(RunEndpoint.list(()), found.writer.contramap[List[Run]](all => Some(all.reverse)), error.writer),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal
        .combineWith(error.signal)
        .map {
          case (None, None)      => Some(p("Asking for your runs"))
          case (Some(Nil), None) =>
            Some(
              p(
                "You have no run. Putting a declared repository's label on an issue, on GitHub, starts one. ",
                "It's here if the label runs as you; the runs a label starts for the organization aren't shown."
              )
            )
          case _ => None
        },
      ul(children <-- found.signal.map(_.getOrElse(Nil)).split(_.name)((name, _, run) => item(name, run)))
    )

  private def item(name: String, run: Signal[Run]): HtmlElement =
    li(
      div(cls := "agent-head", h2(a(href := RunParts.address(name), name)), child <-- run.map(RunParts.state)),
      p(
        cls := "agent-facts",
        child <-- run.map(r => UserPages.repository(r.repository)),
        child.maybe <-- run.map(r => RunParts.issue(r).map(span(" · ", _))),
        child.text <-- run.map(r =>
          (RunParts.when(r) :: List(RunParts.lasted(r)).filter(_.nonEmpty)).mkString(" · ", " · ", "")
        )
      ),
      child.maybe <-- run.map(_.reason.map(p(cls := "agent-detail", _)))
    )
