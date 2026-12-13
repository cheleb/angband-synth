package com.example.maironconsole.app.auth

import com.raquo.laminar.api.L.*
import com.raquo.laminar.nodes.ReactiveHtmlElement
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import com.example.maironconsole.app.{ServerStatus, given}
import com.example.maironconsole.auth.UserToken
import com.example.maironconsole.user.*
import org.scalajs.dom.HTMLDivElement
import org.scalajs.dom.HTMLElement

import scala.scalajs.js

/**
 * The profile is only rendered when a user is logged in; it calls a secured
 * endpoint (the JWT is sent automatically).
 *
 * The scene (`/img/angband-profile.webp`) is a mockup with sample data painted
 * in it: the elements below cover that data with the real one. See the "Scene
 * pages" section of `style.css` for the geometry.
 */
object ProfilePage extends SecuredContent[UserToken]:

  private val userBus = EventBus[UserView]()

  override protected def notlogged: ReactiveHtmlElement[HTMLElement] =
    scene(
      navTag(
        cls := "profile-nav",
        a(href := "/", "Home"),
        a(href := "/login", "Log in"),
        a(href := "/signup", "Sign up")
      ),
      div(
        cls := "profile-sheet",
        h1("Who goes there?"),
        p("Please ", a(href := "/login", "log in"), ".")
      ),
      sessionPanel(p("Not logged in"))
    )

  override protected def init: Unit =
    UserEndpoint.profile(()).emit(userBus)

  override protected def securedContent(userToken: UserToken): ReactiveHtmlElement[HTMLDivElement] =
    scene(
      navTag(
        cls := "profile-nav",
        a(href := "/", "Home"),
        a(href := "/profile", aria.current := "page", "Profile"),
        a(href := "/", "Log out", onClick --> (_ => session.clearUserState()))
      ),
      div(
        cls := "profile-sheet",
        children <-- userBus.events.map { user =>
          List(
            h1(s"${user.firstname} ${user.lastname}"),
            dl(
              field("First name", user.firstname),
              field("Last name", user.lastname),
              field("Email", user.email),
              field("Member since", user.creationDate.toLocalDate.toString)
            )
          )
        }
      ),
      sessionPanel(
        dl(
          field("User ID", userToken.id.toString),
          userToken.expiration.map(epochSecond => field("Expires", new js.Date(epochSecond * 1000.0).toLocaleString()))
        )
      )
    )

  private def scene(content: HtmlElement*): ReactiveHtmlElement[HTMLDivElement] =
    div(
      cls := "scene-page profile-page",
      div(
        cls := "scene",
        content,
        serverPanel,
        a(cls := "profile-back", href := "/", "Back to Wastes")
      )
    )

  private def sessionPanel(content: HtmlElement) =
    sectionTag(cls := "profile-session", h2("Session"), content)

  private def serverPanel =
    sectionTag(cls := "profile-server", h2("Server status"), p(ServerStatus()))

  private def field(name: String, value: String) =
    div(dt(name), dd(value))
