package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import org.scalajs.dom
import zio.*

/**
 * The castle gate of the login scene, which opens on the same scene with an
 * open gate (`/img/angband-login.webp`). See the "Castle gate" section of
 * `style.css`.
 *
 * Nothing opens it yet: step 8c does, once GitHub has sent the person back.
 */
final class CastleGate:

  /**
   * Duration of the animations in `style.css`.
   */
  private val openingTime = 1800.millis
  private val isOpening   = Var(false)

  val opening: Signal[Boolean] = isOpening.signal

  val element: HtmlElement =
    div(
      cls         := "gate",
      aria.hidden := true,
      div(cls := "gate-light"),
      div(cls := "gate-inside"),
      div(cls := "gate-arch", div(cls := "gate-grille")),
      div(cls := "gate-door gate-door-left"),
      div(cls := "gate-door gate-door-right")
    )

  /**
   * Done once the gate is open. At once on phones, where the gate is out of the
   * screen.
   */
  def open: UIO[Unit] =
    (ZIO.succeed {
      isOpening.set(true)
      GateSound.play()
    } *> ZIO.sleep(openingTime)).when(isOnScreen).unit

  private def isOnScreen: Boolean =
    element.ref.getBoundingClientRect().left < dom.window.innerWidth
