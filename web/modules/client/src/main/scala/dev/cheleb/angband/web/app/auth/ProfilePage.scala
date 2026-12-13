package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.account.Account
import dev.cheleb.angband.web.app.{ServerStatus, Session}

/**
 * The scene (`/img/angband-profile.webp`) is a mockup with sample data painted
 * in it: the elements below cover that data with the real one. See the "Scene
 * pages" section of `style.css` for the geometry.
 */
object ProfilePage:

  def apply(): HtmlElement =
    div(
      cls := "scene-page profile-page",
      div(
        cls := "scene",
        children <-- Session.account.map(_.fold(nobody)(signedIn)),
        sectionTag(cls := "profile-server", h2("Server status"), p(ServerStatus())),
        a(cls          := "profile-back", href := "/", "Back to Wastes")
      )
    )

  private def nobody: List[HtmlElement] =
    List(
      navTag(
        cls := "profile-nav",
        a(href := "/", "Home"),
        a(href := "/login", "Log in"),
        a(href := "/register", "Register")
      ),
      div(
        cls := "profile-sheet",
        h1("Who goes there?"),
        p("Please ", a(href := "/login", "log in"), ".")
      ),
      sessionPanel(p("Not logged in"))
    )

  private def signedIn(account: Account): List[HtmlElement] =
    List(
      navTag(
        cls := "profile-nav",
        a(href := "/", "Home"),
        a(href := "/profile", aria.current := "page", "Profile")
      ),
      div(
        cls := "profile-sheet",
        h1(account.github),
        dl(field("GitHub account", account.githubId.toString))
      ),
      sessionPanel(p("Logged in"))
    )

  private def sessionPanel(content: HtmlElement): HtmlElement =
    sectionTag(cls := "profile-session", h2("Session"), content)

  private def field(name: String, value: String) =
    div(dt(name), dd(value))
