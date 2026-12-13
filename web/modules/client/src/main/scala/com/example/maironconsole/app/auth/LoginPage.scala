package com.example.maironconsole.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import frontroute.BrowserNavigation
import com.example.maironconsole.app.{ServerStatus, given}
import com.example.maironconsole.auth.LoginPassword
import com.example.maironconsole.user.*
import org.scalajs.dom
import zio.*
import zio.json.*

/**
 * The scene (`/img/angband-login-closed.webp`) is a mockup with a login form
 * painted in it: `.login-fields` covers the painted fields with the real ones,
 * while the buttons and the sign-up link are clickable areas over the painted
 * ones. See the "Scene pages" section of `style.css` for the geometry.
 *
 * Once logged in, the castle gate opens on the same scene with an open gate
 * (`/img/angband-login.webp`), then the profile is shown.
 */
object LoginPage:

  /**
   * Duration of the animations in the "Castle gate" section of `style.css`.
   */
  private val openingTime = 1800.millis

  def apply(): HtmlElement =
    val credentials  = Var(LoginPassword("", Password("")))
    val showPassword = Var(false)
    val errorBus     = EventBus[Throwable]()
    val opening      = Var(false)
    val gate         = castleGate
    val openGate     = ZIO.succeed {
      opening.set(true)
      GateSound.play()
    } *> ZIO.sleep(openingTime)
    div(
      cls := "scene-page login-page",
      cls("opening") <-- opening.signal,
      div(
        cls := "scene",
        h1(cls := "sr-only", "Angband Synth"),
        gate,
        form(
          div(
            cls := "login-fields",
            label(forId := "login-email", "Email"),
            div(
              cls := "scene-field",
              input(
                idAttr       := "login-email",
                typ          := "text",
                nameAttr     := "username",
                autoComplete := "username",
                controlled(
                  value <-- credentials.signal.map(_.login),
                  onInput.mapToValue --> credentials.updater[String]((c, login) => c.copy(login = login))
                )
              )
            ),
            label(forId := "login-password", "Password"),
            div(
              cls := "scene-field",
              input(
                idAttr := "login-password",
                typ <-- showPassword.signal.map(if _ then "text" else "password"),
                nameAttr     := "password",
                autoComplete := "current-password",
                controlled(
                  value <-- credentials.signal.map(_.password),
                  onInput.mapToValue --> credentials.updater[String]((c, pwd) => c.copy(password = Password(pwd)))
                )
              ),
              button(
                typ        := "button",
                cls        := "login-eye",
                aria.label := "Show password",
                aria.pressed <-- showPassword.signal.map(_.toString),
                eyeIcon,
                onClick --> (_ => showPassword.update(!_))
              )
            ),
            div(
              cls  := "login-error",
              role := "alert",
              child.text <-- errorBus.events.map(_.getMessage())
            )
          ),
          button(
            typ := "submit",
            cls := "login-submit",
            "Log in",
            disabled <-- credentials.signal.map(_.isIncomplete)
          ),
          // TODO: GitHub OAuth, no action yet.
          button(typ := "button", cls        := "login-github", "Log in with GitHub"),
          a(cls      := "login-signup", href := "/signup", "New to the Wastes? Create account"),
          onSubmit.preventDefault.filterNot(_ => opening.now()) --> { _ =>
            GateSound.prepare()
            UserEndpoint
              .login(credentials.now())
              .map(token => session.saveToken(token.toJson))
              .tap(_ => openGate.when(isOnScreen(gate)) *> ZIO.succeed(showProfile()))
              .run(errorBus)
          }
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )

  private def castleGate =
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
   * On phones the gate is out of the screen: no need to wait for it.
   */
  private def isOnScreen(element: HtmlElement): Boolean =
    element.ref.getBoundingClientRect().left < dom.window.innerWidth

  /**
   * Unless the user went elsewhere while the gate was opening.
   */
  private def showProfile(): Unit =
    if dom.window.location.pathname == "/login" then BrowserNavigation.pushState(url = "/profile")

  private def eyeIcon =
    svg.svg(
      svg.viewBox := "0 0 24 24",
      svg.path(
        svg.fillRule := "evenodd",
        svg.d        := "M12 5C6 5 2 12 2 12s4 7 10 7 10-7 10-7-4-7-10-7Zm0 11.5a4.5 4.5 0 1 1 0-9 4.5 4.5 0 0 1 0 9Z" +
          "m0-2.5a2 2 0 1 0 0-4 2 2 0 0 0 0 4Z"
      )
    )
