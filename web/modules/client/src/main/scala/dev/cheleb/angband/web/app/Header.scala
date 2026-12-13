package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*

object Header:

  def apply(): HtmlElement =
    headerTag(
      cls := "app-header",
      a(cls := "brand", href := "/", "Angband"),
      navTag(
        a(href := "/", "Home"),
        child <-- Session.account.map {
          case Some(account) => span(a(href := "/profile", account.github))
          case None          => span(a(href := "/login", "Log in"), a(href := "/register", "Register"))
        }
      )
    )
