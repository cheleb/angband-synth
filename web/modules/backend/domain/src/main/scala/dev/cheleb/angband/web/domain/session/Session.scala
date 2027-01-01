package dev.cheleb.angband.web.domain.session

import java.util.UUID

/**
 * Whose session it is. Only a user has a token: someone who asks to join is
 * known by their GitHub account, and can do nothing in Angband.
 */
enum Session:
  case OfUser(id: UUID, github: String, token: ApiToken)
  case OfStranger(githubId: Long, github: String)

/**
 * Angband's token. It stays on this server: the browser only has the session's
 * cookie.
 */
final class ApiToken(val value: String):
  override def toString: String = "<token>"

/**
 * What a login needs when GitHub sends the browser back.
 */
final case class LoginInProgress(
  state: String,
  codeVerifier: String,
  joining: Option[Joining],
  asking: Option[AskingOrganization] = None
)

/**
 * They log in to ask to join.
 */
final case class Joining(message: Option[String])

/**
 * Not a login: a user asks GitHub to say they own an organization. Who it is
 * was known before: the session's cookie doesn't come with GitHub's redirect.
 */
final case class AskingOrganization(who: Session.OfUser, owner: String, message: Option[String])
