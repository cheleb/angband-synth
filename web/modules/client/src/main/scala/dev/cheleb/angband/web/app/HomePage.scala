package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.{Account, Standing}

/**
 * The scene (`/img/angband.webp`) has a painted title. See the "Scene pages"
 * section of `style.css` for the geometry.
 */
object HomePage:

  def apply(): HtmlElement =
    div(
      cls := "scene-page home-page",
      div(
        cls := "scene",
        h1(cls  := "sr-only", "Angband Synth"),
        div(cls := "scene-status", "Server status ", ServerStatus())
      ),
      auth.LogOut(), // the header isn't shown here
      child <-- Session.account.map {
        case Some(account) if account.standing == Standing.User =>
          loggedIn(account)
        case Some(_) =>
          div(
            cls := "home-actions",
            a(cls := "scene-button", href := "/register", "Your request")
          )
        case None => loggedOut
      }
    )

  /**
   * `painted` when the image has the frame and the label in it.
   */
  final private case class Face(label: String, image: String, painted: Boolean = false)

  /**
   * Closed, a group shows one face. Selected, all its pages, in a row above.
   */
  final private case class Group(closed: Face, pages: List[(Face, String)])

  private val agents  = Face("Agents", "agents", painted = true)
  private val profile = Face("Profile", "panel-brain")

  private val everyones = List(
    Group(
      agents,
      List(
        agents                                  -> Pages.agents,
        Face("Tasks", "runs", painted = true)   -> Pages.runs,
        Face("Repositories", "panel-blueprint") -> Pages.repositories
      )
    ),
    Group(
      profile,
      List(
        profile                                        -> Pages.profile,
        Face("Settings", "dial")                       -> Pages.settings,
        Face("Your organizations", "hologram-network") -> Pages.onboardings
      )
    )
  )

  private val admins = Group(
    Face("Admin", "panel-node-orange"),
    List(
      Face("Overview", "panels-analysis-orange") -> Pages.admin,
      Face("Organizations", "hologram-globe")    -> Pages.organizations,
      Face("People", "network-sphere")           -> Pages.users,
      Face("AI providers", "atom")               -> Pages.aiProviders,
      Face("Images", "panel-node-orange")        -> Pages.agentImages,
      Face("Profiles", "chip")                   -> Pages.agentProfiles
    )
  )

  private def loggedIn(account: Account): HtmlElement =
    val selected = Var(Option.empty[Group])
    div(
      cls := "home-actions",
      account.onboarding.map(owner =>
        a(cls := "scene-button home-task", href := s"/${Pages.onboardings}/$owner", s"Finish onboarding $owner")
      ),
      child.maybe <-- selected.signal.map(_.map(group => div(cls := "home-row", group.pages.map(link)))),
      (everyones ++ Option.when(account.admin)(admins)).map(opener(_, selected))
    )

  private def link(face: Face, page: String): HtmlElement =
    a(cls := "home-image-button", href := s"/$page", show(face))

  private def opener(group: Group, selected: Var[Option[Group]]): HtmlElement =
    button(
      typ        := "button",
      cls        := "home-image-button",
      aria.label := s"${group.closed.label}: ${group.pages.map(_._1.label).mkString(", ")}",
      aria.expanded <-- selected.signal.map(_.contains(group)),
      show(group.closed),
      onClick --> (_ => selected.update(now => Option.unless(now.contains(group))(group)))
    )

  private def show(face: Face): Modifier[HtmlElement] =
    val source = src := s"/img/ai/${face.image}.webp"
    if face.painted then img(source, alt := face.label)
    else span(cls                        := "home-tile", img(source, alt := ""), span(face.label))

  private def loggedOut =
    val error = Var(auth.LogIn.failure)
    div(
      cls := "home-actions",
      ActionButton.errorText(error.signal),
      ActionButton(Session.logIn(), error.writer)(
        cls := "home-frame-button",
        img(src := "/img/login.webp", alt := "Log in with GitHub"),
        auth.GithubButton.mark
      ),
      a(
        cls  := "home-frame-button",
        href := s"/${Pages.register}",
        img(src := "/img/ask-to-join.webp", alt := "Ask to join")
      )
    )
