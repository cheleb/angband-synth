package com.example.maironconsole.app

import com.raquo.laminar.api.L.*

object Header:

  def apply(): HtmlElement =
    headerTag(
      cls := "app-header",
      a(cls := "brand", href := "/", "Angband"),
      navTag(
        a(href := "/", "Home"),
        child <-- session(loggedOut)(token =>
          span(
            a(href := "/profile", token.email),
            a(href := "/", "Log out", onClick --> (_ => session.clearUserState()))
          )
        )
      )
    )

  private def loggedOut =
    span(
      a(href := "/login", "Log in"),
      a(href := "/signup", "Sign up")
    )
