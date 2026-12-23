package dev.cheleb.angband.web.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.{Account, Standing}
import dev.cheleb.angband.web.app.{ActionButton, ServerStatus, Session}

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
    val error = Var(Option.empty[String])
    List(
      navTag(
        cls := "profile-nav",
        a(href := "/", "Home"),
        a(href := "/profile", aria.current := "page", "Profile"),
        a(href := s"/${Pages.settings}", "Settings")
      ),
      div(
        cls := "profile-sheet",
        h1(account.github),
        dl(field("GitHub account", account.github), field("Standing", standing(account)))
      ),
      sessionPanel(
        div(
          p("Logged in"),
          ActionButton(Session.logOut, error.writer)(cls := "link-button", "Sign out"),
          ActionButton.errorText(error.signal)
        )
      )
    )

  private def standing(account: Account): String =
    account.standing match
      case Standing.User => if account.admin then "Admin" else "User"
      case other         => other.name.capitalize

  private def sessionPanel(content: HtmlElement): HtmlElement =
    sectionTag(cls := "profile-session", h2("Session"), content)

  private def field(name: String, value: String) =
    div(dt(name), dd(value))
