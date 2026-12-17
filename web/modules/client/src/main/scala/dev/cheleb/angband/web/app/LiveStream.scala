package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom

/**
 * A stream of the server's events, for as long as the element it's on is there.
 * The browser's `EventSource` opens one that ended again; `opened` runs each
 * time.
 */
final class LiveStream(path: String, opened: () => Unit = () => ())(events: (String, String => Unit)*):

  private val connected = Var(false)
  private var source    = Option.empty[dom.EventSource]
  private var retry     = Option.empty[Int]

  val live: Signal[Boolean] = connected.signal

  def whileMounted: Modifier[HtmlElement] = onMountUnmountCallback(_ => open(), _ => close())

  private def open(): Unit =
    val stream = dom.EventSource(path)
    source = Some(stream)
    stream.onopen = _ =>
      connected.set(true)
      opened()
    events.foreach((name, receive) =>
      stream.addEventListener[dom.MessageEvent](name, event => receive(event.data.toString))
    )
    stream.onerror = _ =>
      connected.set(false)
      // The browser gives up when it's answered with an error: angband-api restarting is one. Not us.
      if stream.readyState == dom.EventSource.CLOSED then
        Session.refresh.run
        retry = Some(dom.window.setTimeout(() => open(), 5_000))

  def close(): Unit =
    connected.set(false)
    source.foreach(_.close())
    retry.foreach(dom.window.clearTimeout)
