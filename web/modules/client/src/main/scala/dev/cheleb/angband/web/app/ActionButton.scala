package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * A button that calls the server: disabled while it runs, and what went wrong
 * goes to `error`.
 */
object ActionButton:

  def apply(action: => RIO[BackendClient, Unit], error: Observer[Option[String]])(
    content: Modifier[HtmlElement]*
  ): HtmlElement =
    val running = Var(false)
    button(
      typ := "button",
      disabled <-- running,
      onClick --> { _ =>
        running.set(true)
        error.onNext(None)
        action
          .catchAll(failure => ZIO.succeed(error.onNext(Some(messageOf(failure)))))
          .ensuring(ZIO.succeed(running.set(false)))
          .run
      },
      content
    )

  def errorText(error: Signal[Option[String]]): Modifier[HtmlElement] =
    child.maybe <-- error.map(_.map(message => p(cls := "scene-error", role := "alert", message)))

  /**
   * The server's errors are written for people (`HttpError`); the browser's own
   * aren't.
   */
  def messageOf(failure: Throwable): String =
    failure match
      case dev.cheleb.angband.web.domain.errors.HttpError(status, message, _)
          if !status.isServerError || status.code == 503 =>
        message
      case _ => "Angband doesn't answer: try again"
