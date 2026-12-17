package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.account.Standing
import dev.cheleb.angband.web.agent.Agent
import dev.cheleb.angband.web.app.{ActionButton, Session}
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import org.scalajs.dom
import zio.*

import java.time.OffsetDateTime
import scala.scalajs.js

/**
 * What the agents' list and an agent's page share.
 */
object AgentParts:

  def address(agent: String): String = s"/${Pages.agents}/$agent"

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
            case dev.cheleb.angband.web.domain.errors.HttpError(status, _, _) if status.code == 401 => Session.refresh
            case failure                                                                            => ZIO.succeed(error.onNext(Some(ActionButton.messageOf(failure))))
          }
          .run
    }

  def state(agent: Agent): HtmlElement = span(cls := s"chip ${tone(agent.state)}", agent.state)

  private def tone(state: String): String =
    state match
      case "ready"    => "good"
      case "starting" => "busy"
      case _          => "bad"

  /**
   * An expired grant is still `accepted`: the date says it.
   */
  def grant(agent: Agent): HtmlElement =
    agent.grant.state match
      case "accepted" => agent.grant.expiresAt.fold(span("Accepted"))(at => untilWhen(at))
      case "refused"  => span(cls := "bad-text", s"Refused${agent.grant.reason.fold("")(": " + _)}")
      case "missing"  => span(cls := "bad-text", "No grant")
      case other      => span(other.capitalize)

  private def untilWhen(at: OffsetDateTime): HtmlElement =
    val left = at.toInstant.toEpochMilli - js.Date.now().toLong
    if left <= 0 then span(cls := "bad-text", s"Expired ${lasting(-left)} ago")
    else span(s"Expires in ${lasting(left)}")

  private def lasting(millis: Long): String =
    val minutes = millis / 60_000
    if minutes < 1 then "less than a minute"
    else if minutes < 60 then s"$minutes min"
    else if minutes < 48 * 60 then s"${minutes / 60} h ${minutes % 60} min"
    else s"${minutes / (24 * 60)} days"

  def repository(agent: Agent): HtmlElement =
    a(href := s"https://github.com/${agent.repository}", target := "_blank", rel := "noreferrer", agent.repository)
