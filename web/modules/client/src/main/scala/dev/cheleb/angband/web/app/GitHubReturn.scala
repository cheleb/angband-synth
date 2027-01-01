package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.admin.{GitHubCode, GitHubInstallation}
import dev.cheleb.angband.web.http.endpoints.OrganizationEndpoint
import dev.cheleb.ziotapir.*
import org.scalajs.dom
import zio.*

/**
 * What GitHub's redirects bring to an organization's page while it is
 * onboarded: its code once it made the App (`code`, `state`), then the
 * installation (`installation_id`). `page` is the address without them: a
 * reload doesn't send them again.
 */
final class GitHubReturn(owner: String, page: String):

  private val params            = dom.URLSearchParams(dom.window.location.search)
  private def got(name: String) = Option(params.get(name)).filter(_.nonEmpty)

  private val (code, state, installation) = (got("code"), got("state"), got("installation_id"))

  if code.isDefined || installation.isDefined then dom.window.history.replaceState(null, "", page)

  def installed: Boolean = installation.isDefined

  /**
   * Gives them to angband-api; with the code, leaves for GitHub's page that
   * installs the App.
   */
  def carryOn(status: Observer[Option[String]]): RIO[BackendClient, Unit] =
    def say(text: Option[String]) = ZIO.succeed(status.onNext(text))
    (code, state, installation) match
      case (Some(c), Some(s), _) =>
        say(Some("Angband keeps the App's key…")) *>
          OrganizationEndpoint.app((owner, GitHubCode(c, s))).flatMap { o =>
            say(o.installUrl.map(_ => "The App is made and its key kept. Now install it, on GitHub…")) *>
              ZIO.succeed(o.installUrl.foreach(dom.window.location.assign))
          }
      case (_, _, Some(id)) =>
        say(Some("Angband checks the installation…")) *>
          OrganizationEndpoint.installation((owner, GitHubInstallation(id))).unit
      case _ => ZIO.unit
