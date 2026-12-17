package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.Forms

/**
 * For how long an agent may use and reach what it's given.
 */
object Durations:

  /**
   * In seconds, as a page's select holds text. Eight hours is angband-api's own
   * default.
   */
  val usual = "28800"

  private val all =
    List("3600" -> "1 hour", "14400" -> "4 hours", usual -> "8 hours", "86400" -> "1 day", "259200" -> "3 days")

  def choice(chosen: Var[String]): HtmlElement = Forms.choice(all, chosen)
