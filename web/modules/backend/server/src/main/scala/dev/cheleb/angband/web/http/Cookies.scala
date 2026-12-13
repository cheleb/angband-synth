package dev.cheleb.angband.web.http

import sttp.model.headers.{Cookie, CookieValueWithMeta}
import zio.*

/**
 * Scripts can't read them, and `__Host-` makes the browser refuse one that
 * isn't `Secure`, or that another host of the domain sets.
 */
object Cookies:
  val session = "__Host-angband-session"
  val login   = "__Host-angband-login"

  /**
   * Never sent with a request that starts on another site.
   */
  def ofSession(value: String, lasts: Duration): CookieValueWithMeta = make(value, lasts, Cookie.SameSite.Strict)

  /**
   * `Lax`: GitHub's redirect back starts on another site.
   */
  def ofLogin(value: String, lasts: Duration): CookieValueWithMeta = make(value, lasts, Cookie.SameSite.Lax)

  val noSession: CookieValueWithMeta = ofSession("", Duration.Zero)
  val noLogin: CookieValueWithMeta   = ofLogin("", Duration.Zero)

  private def make(value: String, lasts: Duration, sameSite: Cookie.SameSite) =
    CookieValueWithMeta.unsafeApply(
      value,
      maxAge = Some(lasts.toSeconds),
      path = Some("/"),
      secure = true,
      httpOnly = true,
      sameSite = Some(sameSite)
    )
