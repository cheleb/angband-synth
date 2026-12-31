package dev.cheleb.angband.web.app.agent

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agent.Agent
import dev.cheleb.angband.web.app.HarnessLogo
import dev.cheleb.angband.web.app.UserPages.*

import java.time.OffsetDateTime
import scala.scalajs.js

/**
 * What the agents' list and an agent's page share.
 */
object AgentParts:

  def address(agent: String): String = s"/${Pages.agents}/$agent"

  def state(agent: Agent): HtmlElement = chip(tone(agent.state), agent.state)

  private def tone(state: String): String =
    state match
      case "ready"    => "good"
      case "starting" => "busy"
      case _          => "bad"

  /**
   * On the agent's page: why there's nothing to open, when there isn't.
   */
  def harness(agent: Agent): HtmlElement =
    agent.harness.fold(span("Not recorded: it started before Angband recorded it"))(HarnessLogo.named)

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
