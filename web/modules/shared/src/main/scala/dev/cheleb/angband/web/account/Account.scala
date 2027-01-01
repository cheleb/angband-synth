package dev.cheleb.angband.web.account

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * Who is signed in, as the pages show them. `admin` is for what the pages show:
 * angband-api decides, at each call. `onboarding`: the organizations an admin
 * accepted them to onboard, still to finish.
 */
final case class Account(
  github: String,
  standing: Standing,
  admin: Boolean = false,
  askedAt: Option[OffsetDateTime] = None,
  reason: Option[String] = None,
  onboarding: List[String] = Nil
) derives JsonCodec,
      Schema

/**
 * Nobody, when the browser has no session.
 */
final case class WhoAmI(account: Option[Account]) derives JsonCodec, Schema

/**
 * Where someone stands with Angband.
 */
enum Standing(val name: String):
  case User      extends Standing("user")
  case Stranger  extends Standing("stranger")
  case Waiting   extends Standing("waiting")
  case Refused   extends Standing("refused")
  case Suspended extends Standing("suspended")

  /**
   * An admin said yes since they logged in: they have to log in again, for a
   * user's session.
   */
  case Approved extends Standing("approved")

object Standing:
  given JsonCodec[Standing] =
    JsonCodec.string.transformOrFail(name => values.find(_.name == name).toRight(s"standing $name"), _.name)

  given Schema[Standing] = Schema.derivedEnumeration[Standing](encode = Some(_.name))

/**
 * `joining` when they log in to ask to join.
 */
final case class LoginRequest(joining: Option[JoinRequest]) derives JsonCodec, Schema

final case class JoinRequest(message: Option[String]) derives JsonCodec, Schema

/**
 * GitHub's page, where to send the browser.
 */
final case class LoginStarted(url: String) derives JsonCodec, Schema

/**
 * Why a login didn't work: in the home page's address, as GitHub's answer comes
 * through a redirect.
 */
enum LoginFailure(val name: String):
  case Expired     extends LoginFailure("expired")
  case Refused     extends LoginFailure("refused")
  case Suspended   extends LoginFailure("suspended")
  case Unavailable extends LoginFailure("unavailable")

object LoginFailure:
  val parameter = "failed"
