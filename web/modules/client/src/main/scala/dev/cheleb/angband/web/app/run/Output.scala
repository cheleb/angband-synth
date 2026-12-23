package dev.cheleb.angband.web.app.run

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.{LiveStream, UserPages}
import dev.cheleb.angband.web.http.endpoints.RunEndpoint
import dev.cheleb.angband.web.run.{OutputEnd, RunOwner}
import org.scalajs.dom
import zio.json.*

/**
 * What a run writes, as it writes it. The text goes straight into the page's
 * `pre`, as text and never as HTML: a run may write anything.
 */
object Output:

  /**
   * In characters. The oldest go first.
   */
  private val kept = 1_000_000

  /**
   * A terminal's colours and cursor moves.
   */
  private val escapes = "\u001b\\[[0-?]*[ -/]*[@-~]".r

  private enum State:
    case Following
    case Ended(problem: Option[String])

  def apply(owner: RunOwner, run: String): HtmlElement =
    val state = Var[State](State.Following)
    val some  = Var(false)
    val cut   = Var(false)
    val text  = pre(cls := "output", tabIndex := 0, aria.label := "The run's output", hidden <-- some.signal.map(!_))

    val command = owner match
      case RunOwner.Me           => s"angband output $run"
      case RunOwner.Organization => s"angband output $run --organization"

    val shown = Shown(text.ref)

    // Opened again, the stream starts from the beginning.
    def clear(): Unit =
      shown.clear()
      some.set(false)
      cut.set(false)

    lazy val stream: LiveStream = LiveStream(RunEndpoint.outputPath(owner, run), () => clear())(
      RunEndpoint.outputEvent -> (_.fromJson[String].foreach { written =>
        some.set(true)
        if shown.append(escapes.replaceAllIn(written, "")) then cut.set(true)
      }),
      RunEndpoint.endEvent -> { end =>
        stream.close()
        state.set(State.Ended(end.fromJson[OutputEnd].toOption.flatMap(_.problem)))
      }
    )

    sectionTag(
      cls := "decisions",
      stream.whileMounted,
      div(
        cls := "agent-head",
        h2("Output"),
        child <-- state.signal.combineWith(stream.live).map {
          case (State.Ended(None), _)   => UserPages.chip("good", "complete")
          case (State.Ended(_), _)      => UserPages.chip("bad", "gone")
          case (State.Following, true)  => UserPages.chip("good", "live")
          case (State.Following, false) => UserPages.chip("busy", "connecting")
        }
      ),
      child.maybe <-- state.signal.combineWith(some.signal).map {
        case (State.Ended(Some(problem)), _) => Some(p(problem))
        case (State.Ended(None), false)      => Some(p("It wrote nothing."))
        case (State.Following, false)        => Some(p("Nothing yet."))
        case _                               => None
      },
      child.maybe <-- cut.signal.map(
        Option.when(_)(p("The beginning isn't shown: ", code(command), " has it all."))
      ),
      text
    )

  /**
   * The text shown, at most `kept` characters of it.
   */
  private final class Shown(in: dom.Element):

    private var size = 0

    def clear(): Unit =
      in.textContent = ""
      size = 0

    /**
     * Follows the end, unless the reader has scrolled up. True if the beginning
     * had to go.
     */
    def append(text: String): Boolean =
      val atEnd = in.scrollTop + in.clientHeight >= in.scrollHeight - 30
      in.appendChild(dom.document.createTextNode(text))
      size += text.length
      val tooLong = size > kept
      while size > kept && in.childNodes.length > 1 do
        size -= in.firstChild.textContent.length
        in.removeChild(in.firstChild)
      if atEnd then in.scrollTop = in.scrollHeight
      tooLong
