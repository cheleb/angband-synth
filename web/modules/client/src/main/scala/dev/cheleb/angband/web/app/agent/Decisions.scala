package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.agent.Decision
import dev.cheleb.angband.web.app.Session
import dev.cheleb.angband.web.http.endpoints.AgentEndpoint
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom
import zio.json.*

import scala.scalajs.js

/**
 * An agent's requests and the gateway's verdicts, as they come. The browser's
 * `EventSource` opens a stream that ended again, from the last one it saw.
 */
object Decisions:

  /**
   * The oldest go first: a busy agent would fill the page's memory.
   */
  private val kept = 500

  def apply(agent: String): HtmlElement =
    val seen       = Var(Vector.empty[Decision])
    val live       = Var(false)
    val onlyDenied = Var(false)
    val shown      =
      seen.signal.combineWith(onlyDenied.signal).map((all, only) => if only then all.filter(_.denied) else all)
    val following = Following(agent, seen, live)
    sectionTag(
      cls := "decisions",
      onMountUnmountCallback(
        _ => following.open(),
        _ => following.close()
      ),
      div(
        cls := "agent-head",
        h2("Requests"),
        span(
          cls <-- live.signal.map(if _ then "chip good" else "chip busy"),
          role := "status",
          child.text <-- live.signal.map(if _ then "live" else "connecting")
        ),
        label(
          cls := "only-denied",
          input(
            typ := "checkbox",
            controlled(checked <-- onlyDenied.signal, onInput.mapToChecked --> onlyDenied.writer)
          ),
          "Denied only"
        )
      ),
      child.maybe <-- shown.combineWith(onlyDenied.signal).map { (some, only) =>
        Option.when(some.isEmpty)(p(if only then "Nothing denied." else "No request in the last ten minutes."))
      },
      div(
        cls := "table-scroll",
        hidden <-- shown.map(_.isEmpty),
        table(
          thead(tr(th("Time"), th("Verdict"), th("Request"), th("Secrets, or why not"))),
          // The newest first. Two requests may be the same to the millisecond: their place tells them apart.
          tbody(children <-- shown.map(_.reverseIterator.map(row).toList))
        )
      )
    )

  /**
   * The stream, for as long as the page is there.
   */
  private final class Following(agent: String, seen: Var[Vector[Decision]], live: Var[Boolean]):

    private var source = Option.empty[dom.EventSource]
    private var retry  = Option.empty[Int]

    def open(): Unit =
      val opened = dom.EventSource(AgentEndpoint.decisionsPath(agent))
      source = Some(opened)
      opened.onopen = _ => live.set(true)
      opened.addEventListener[dom.MessageEvent](
        AgentEndpoint.decisionEvent,
        event =>
          event.data.toString.fromJson[Decision].foreach { decision =>
            // Opened again, the stream starts with some we have.
            seen.update(all => if all.contains(decision) then all else (all :+ decision).takeRight(kept))
          }
      )
      opened.onerror = _ =>
        live.set(false)
        // The browser gives up when it's answered with an error: angband-api restarting is one. Not us.
        if opened.readyState == dom.EventSource.CLOSED then
          Session.refresh.run
          retry = Some(dom.window.setTimeout(() => open(), 5_000))

    def close(): Unit =
      source.foreach(_.close())
      retry.foreach(dom.window.clearTimeout)

  private def row(d: Decision): HtmlElement =
    tr(
      cls := (if d.denied then "denied" else "allowed"),
      td(title := d.time.toString, new js.Date(d.time.toInstant.toEpochMilli.toDouble).toLocaleTimeString()),
      td(span(cls := s"chip ${if d.denied then "bad" else "good"}", if d.leaked then "leak" else d.verdict)),
      td(cls := "request", strong(d.method), s" ${d.host}", wbr(), d.path),
      td(if d.denied then why(d) else d.secrets.filter(_.nonEmpty).fold("none")(_.mkString(", ")))
    )

  private def why(d: Decision): String =
    List(d.reason, d.detail).flatten match
      case Nil  => "no reason given"
      case some => some.distinct.mkString(": ")
