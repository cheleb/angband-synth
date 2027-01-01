package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.admin.{GitHubOrganization, OrganizationController}
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.SessionService
import zio.*
import zio.http.*

import java.net.URI
import java.nio.charset.StandardCharsets.UTF_8

/**
 * Onboarding a GitHub organization (step 14e) starts here: `onboard/<owner>`
 * asks angband-api for Angband's App manifest, and answers a page whose one
 * form posts it to GitHub, as GitHub's manifest flow wants. GitHub then sends
 * the browser to `organizations/<owner>`, with its code, then again once the
 * App is installed; that page carries on. Someone accepted to onboard it
 * (plans/organization-requests.md) isn't an admin: with `from=onboardings`,
 * GitHub sends them to `onboardings/<owner>`, their own page. It only says
 * where to go back: who may start is angband-api's to say.
 *
 * A document of its own: the others' policy lets no form go anywhere
 * (`form-action 'none'`). This one lets its form go to GitHub, and nothing else
 * run: no script, no style but this server's.
 */
object Onboard:

  private val from = "from"

  def routes(origin: String, sessions: SessionService, angband: AngbandClient): Routes[Any, Response] =
    Routes(
      Method.GET / Pages.onboard / string("owner") ->
        handler((owner: String, request: Request) => start(origin, sessions, angband, owner, request))
    )

  /**
   * The page's policy: its form may go to `github` (GitHub's origin, from the
   * form's address angband-api gives), nowhere else.
   */
  def policy(github: String): String =
    s"default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action $github; " +
      "frame-ancestors 'none'"

  /**
   * A `GET`, from a link on the Organizations page: it changes nothing here nor
   * in angband-api (the manifest's state is signed, not kept), and the
   * session's cookie, `SameSite=Strict`, comes only from Angband's own pages.
   */
  private def start(
    origin: String,
    sessions: SessionService,
    angband: AngbandClient,
    owner: String,
    request: Request
  ): UIO[Response] =
    val appName = request.queryParameters.getAll("appName").headOption.map(_.trim).filter(_.nonEmpty)
    val pages   =
      if request.queryParameters.getAll(from).contains(Pages.onboardings) then Pages.onboardings
      else Pages.organizations
    val back                                 = s"$origin/$pages/$owner"
    def message(status: Status, why: String) = refusal(status, why, pages)
    (for
      _ <- ZIO
             .fail(message(Status.BadRequest, s"$owner isn't a GitHub organization's login"))
             .unless(OrganizationController.loginPattern.matches(owner))
      _ <- ZIO
             .fail(message(Status.BadRequest, s"An App's name: ${GitHubOrganization.appNameMax} characters at most"))
             .when(appName.exists(_.length > GitHubOrganization.appNameMax))
      key      = request.cookie(Cookies.session).map(_.content)
      session <- ZIO
                   .foreach(key)(sessions.find)
                   .map(_.flatten)
                   .orElseFail(message(Status.ServiceUnavailable, "Try again"))
      user <- session match
                case Some(user: Session.OfUser) => ZIO.succeed(user)
                case Some(_)                    => ZIO.fail(message(Status.Forbidden, "You aren't a user"))
                case None                       => ZIO.fail(message(Status.Unauthorized, "You aren't signed in"))
      manifest <- angband
                    .startOrganization(user.token.value, OrganizationStart(owner, back, Some(back), appName))
                    .mapError {
                      case ApiFailure.Refused(p) =>
                        message(Status.fromInt(p.status), p.detail.getOrElse(p.title))
                      case failure => message(Status.BadGateway, s"angband-api didn't answer: ${failure.getMessage}")
                    }
      github <- ZIO
                  .attempt(URI(manifest.formUrl))
                  .filterOrFail(u => u.getScheme == "https" || u.getScheme == "http")(())
                  .map(u => s"${u.getScheme}://${u.getRawAuthority}")
                  .orElseFail(message(Status.BadGateway, "angband-api's form address isn't one"))
      _ <- ZIO.logInfo(s"organization $owner: onboarding started, by ${user.id}")
    yield page(owner, manifest, github, pages)).merge

  private def page(owner: String, manifest: OrganizationManifest, github: String, pages: String): Response =
    val o = escape(owner)
    html(
      Status.Ok,
      policy(github),
      s"""<!DOCTYPE html>
         |<html lang="en"><head><meta charset="utf-8"><title>Angband: onboard $o</title></head>
         |<body>
         |<h1>Onboard $o</h1>
         |<p>GitHub makes Angband's App on <b>$o</b>, from the description below, then sends you back to Angband,
         |which keeps its key in the secret store. Then you install it on the repositories Angband may reach.</p>
         |<p>Sign in to GitHub as an owner of $o first. This page works for an hour at most.</p>
         |<form action="${escape(manifest.formUrl)}" method="post">
         |<input type="hidden" name="manifest" value="${escape(manifest.manifest)}">
         |<button type="submit">Create the App on GitHub</button>
         |</form>
         |<p><a href="/$pages">Back to the organizations</a></p>
         |</body></html>
         |""".stripMargin
    )

  private def refusal(status: Status, why: String, pages: String): Response =
    html(
      status,
      policy("'none'"),
      s"""<!DOCTYPE html>
         |<html lang="en"><head><meta charset="utf-8"><title>Angband: onboarding</title></head>
         |<body><p>${escape(why)}</p><p><a href="/$pages">Back to the organizations</a></p></body></html>
         |""".stripMargin
    )

  private def html(status: Status, policy: String, body: String): Response =
    Response(
      status,
      Headers(
        Header.ContentType(MediaType.text.html, charset = Some(UTF_8)),
        Header.Custom("Content-Security-Policy", policy),
        Header.Custom("Cache-Control", "no-store")
      ),
      Body.fromString(body)
    )

  private[http] def escape(s: String): String =
    s.flatMap {
      case '&'   => "&amp;"
      case '<'   => "&lt;"
      case '>'   => "&gt;"
      case '"'   => "&quot;"
      case '\''  => "&#39;"
      case other => other.toString
    }
