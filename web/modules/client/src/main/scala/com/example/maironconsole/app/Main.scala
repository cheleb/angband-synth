package com.example.maironconsole.app

import com.raquo.laminar.api.L.*
import frontroute.LinkHandler
import org.scalajs.dom

@main def main(): Unit =
  val app =
    div(
      onMountCallback(_ => session.loadUserState()),
      Header(),
      Router()
    ).amend(LinkHandler.bind)

  render(dom.document.getElementById("app"), app)
