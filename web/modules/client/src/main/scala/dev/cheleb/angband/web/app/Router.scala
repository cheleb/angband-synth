package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.run.RunOwner
import frontroute.*

/**
 * Client side routes. Internal links (`a(href := "/...")`) are intercepted by
 * `LinkHandler` (see Main) and do not reload the page.
 */
object Router:

  def apply(): HtmlElement =
    mainTag(
      routes(
        div(
          firstMatch(
            (pathEnd | path("index.html")) {
              HomePage()
            },
            path(Pages.register) {
              auth.RegisterPage()
            },
            path(Pages.profile) {
              auth.ProfilePage()
            },
            path(Pages.agents) {
              agent.AgentsPage()
            },
            path(Pages.agents / segment) { name =>
              agent.AgentPage(name)
            },
            path(Pages.runs) {
              run.RunsPage(RunOwner.Me)
            },
            path(Pages.runs / segment) { name =>
              run.RunPage(RunOwner.Me, name)
            },
            path(Pages.organizationRuns) {
              run.RunsPage(RunOwner.Organization)
            },
            path(Pages.organizationRuns / segment) { name =>
              run.RunPage(RunOwner.Organization, name)
            },
            path(Pages.repositories) {
              repository.RepositoriesPage()
            },
            path(Pages.settings) {
              personal.SettingsPage()
            },
            path(Pages.requests) {
              admin.RequestsPage()
            },
            path(Pages.users) {
              admin.UsersPage()
            },
            path(Pages.agentProfiles) {
              admin.ProfilesPage()
            },
            path(Pages.organizations) {
              admin.OrganizationsPage()
            },
            path(Pages.organizations / segment) { owner =>
              admin.OrganizationsPage.one(owner)
            },
            path(Pages.anthropic) {
              admin.AnthropicPage()
            },
            path(Pages.google) {
              admin.GooglePage()
            }
          ),
          noneMatched {
            div(cls := "panel", h1("404"), p("Page not found"))
          }
        )
      )
    )
