package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.Standing
import dev.cheleb.angband.web.domain.errors.HttpError
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom
import zio.*

/**
 * What the pages of a user's agents and runs share.
 */
object UserPages:

  /**
   * For users only. The server refuses anyone else.
   */
  def forUsers(content: => HtmlElement): Signal[HtmlElement] =
    Session.state
      .map {
        case Session.State.Checking    => "checking"
        case Session.State.Unreachable => "unreachable"
        case Session.State.Known(a)    => if a.exists(_.standing == Standing.User) then "user" else "other"
      }
      .distinct
      .map {
        case "checking"    => p("Asking the server who you are")
        case "unreachable" => p("Angband doesn't answer: try again later.")
        case "user"        => content
        case _             => p("This page is for Angband's users. ", a(href := s"/${Pages.login}", "Log in"))
      }

  /**
   * Now, then every few seconds while the element is there and the tab is
   * looked at: angband-api has no stream of these. What was read stays when a
   * read fails.
   */
  def readAgain[A](
    read: => RIO[BackendClient, A],
    into: Observer[A],
    error: Observer[Option[String]]
  ): Modifier[HtmlElement] =
    EventStream.periodic(5_000) --> { _ =>
      if !dom.document.hidden then
        read
          .map { a =>
            error.onNext(None)
            into.onNext(a)
          }
          .catchAll {
            case HttpError(status, _, _) if status.code == 401 => Session.refresh
            case failure                                       => ZIO.succeed(error.onNext(Some(ActionButton.messageOf(failure))))
          }
          .run
    }

  def lasting(millis: Long): String =
    val minutes = millis / 60_000
    if minutes < 1 then "less than a minute"
    else if minutes < 60 then s"$minutes min"
    else if minutes < 48 * 60 then s"${minutes / 60} h ${minutes % 60} min"
    else s"${minutes / (24 * 60)} days"

  def repository(name: String): HtmlElement = outside(s"https://github.com/$name", name)

  def outside(address: String, text: String): HtmlElement =
    a(href := address, target := "_blank", rel := "noreferrer", text)

  def field(name: String, value: HtmlElement): HtmlElement = div(dt(name), dd(value))

  def chip(tone: String, text: String): HtmlElement = span(cls := s"chip $tone", text)
