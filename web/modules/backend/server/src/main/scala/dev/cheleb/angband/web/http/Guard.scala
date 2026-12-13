package dev.cheleb.angband.web.http

import zio.*
import zio.http.*

/**
 * What every answer carries, and which requests may change something.
 */
object Guard:

  /**
   * A page of another site can send a request here, and the browser may add the
   * session's cookie: `SameSite=Strict` stops it, but not for another host of
   * the same site. `Origin` says which page it comes from, and scripts can't
   * change it.
   */
  def sameOrigin(origin: String): HandlerAspect[Any, Unit] =
    HandlerAspect.interceptIncomingHandler(
      Handler.fromFunctionZIO[Request] { request =>
        val reads = request.method == Method.GET || request.method == Method.HEAD
        if reads || request.rawHeader("origin").contains(origin) then ZIO.succeed((request, ()))
        else ZIO.fail(Response.text("This request doesn't come from Angband's pages").status(Status.Forbidden))
      }
    )

  val headers: HandlerAspect[Any, Unit] = adding(
    "X-Content-Type-Options"    -> "nosniff",
    "Referrer-Policy"           -> "same-origin",
    "X-Frame-Options"           -> "DENY",
    "Strict-Transport-Security" -> "max-age=31536000"
  )

  /**
   * Scripts, styles, images and calls: this host only. The hash is of `display:
   * contents`, the one inline style in the pages: frontroute's `routes` sets
   * it.
   */
  val contentPolicy: HandlerAspect[Any, Unit] = adding(
    "Content-Security-Policy" ->
      ("default-src 'self'; style-src 'self' 'unsafe-hashes' 'sha256-tcbDxjMo+xKqM21aCGYbs/QAJqB7yUXC06oPWDapBgc='; " +
        "object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
  )

  val neverStored: HandlerAspect[Any, Unit] = adding("Cache-Control" -> "no-store")

  private def adding(values: (String, String)*): HandlerAspect[Any, Unit] =
    HandlerAspect.updateHeaders(_ ++ Headers(values.map(Header.Custom(_, _))*))
