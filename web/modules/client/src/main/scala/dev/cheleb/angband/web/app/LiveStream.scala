package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom

import scala.scalajs.js

/**
 * A stream of the server's events, for as long as the element it's on is there.
 * The browser's `EventSource` opens one that ended again; `opened` runs each
 * time.
 *
 * A page one leaves may be kept whole, for the Back button, its streams open. A
 * browser has six connections to a host over HTTP/1.1: three such pages, and
 * the next one waits for ever. So a stream closes as its page is left, and
 * opens again if the page comes back.
 */
final class LiveStream(path: String, opened: () => Unit = () => ())(events: (String, String => Unit)*):

  private val connected = Var(false)
  private var wanted    = false
  private var source    = Option.empty[dom.EventSource]
  private var retry     = Option.empty[Int]

  private val left: js.Function1[dom.Event, Unit] = _ => stop()
  private val back: js.Function1[dom.Event, Unit] = _ => if wanted && source.isEmpty then open()

  val live: Signal[Boolean] = connected.signal

  def whileMounted: Modifier[HtmlElement] = onMountUnmountCallback(
    _ =>
      dom.window.addEventListener("pagehide", left)
      dom.window.addEventListener("pageshow", back)
      wanted = true
      open()
    ,
    _ =>
      dom.window.removeEventListener("pagehide", left)
      dom.window.removeEventListener("pageshow", back)
      close()
  )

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

  /**
   * For good, unless the element is mounted again.
   */
  def close(): Unit =
    wanted = false
    stop()

  private def stop(): Unit =
    connected.set(false)
    source.foreach(_.close())
    source = None
    retry.foreach(dom.window.clearTimeout)
    retry = None
