package com.example.maironconsole.app

import com.raquo.laminar.api.L.*
import frontroute.*

/**
 * Client side routes. Internal links (`a(href := "/...")`) are intercepted by
 * `LinkHandler` (see Main) and do not reload the page.
 */
object Router:

  def apply(): HtmlElement =
    mainTag(
      routes(
        div(
          firstMatch(
            (pathEnd | path("index.html")) {
              HomePage()
            },
            path("login") {
              auth.LoginPage()
            },
            path("signup") {
              auth.SignupPage()
            },
            path("profile") {
              auth.ProfilePage()
            }
          ),
          noneMatched {
            div(cls := "panel", h1("404"), p("Page not found"))
          }
        )
      )
    )
