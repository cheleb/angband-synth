package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.laminar.*
import frontroute.LinkHandler
import org.scalajs.dom

@main def main(): Unit =
  val app =
    div(
      Header(),
      Router()
    ).amend(LinkHandler.bind)

  Session.refresh.run
  render(dom.document.getElementById("app"), app)
