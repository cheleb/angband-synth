package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.Standing

object Header:

  def apply(): HtmlElement =
    headerTag(
      cls := "app-header",
      a(cls := "brand", href := "/", "Angband"),
      navTag(
        child <-- Session.account.map {
          case Some(account) if account.standing == Standing.User =>
            span(
              a(href := s"/${Pages.agents}", "Agents"),
              a(href := s"/${Pages.runs}", "Runs"),
              a(href := s"/${Pages.repositories}", "Repositories"),
              a(href := s"/${Pages.settings}", "Settings"),
              Option.when(account.onboarding.nonEmpty)(
                a(
                  href       := s"/${Pages.onboardings}",
                  aria.label := s"Organizations to onboard: ${account.onboarding.size}",
                  s"Onboarding (${account.onboarding.size})"
                )
              ),
              Option.when(account.admin)(a(href := s"/${Pages.admin}", "Admin")),
              a(href := "/profile", account.github)
            )
          case Some(account) => span(a(href := "/register", account.github))
          case None          => span(auth.LogIn.link("Log in"), a(href := "/register", "Register"))
        }
      ),
      auth.LogOut()
    )
