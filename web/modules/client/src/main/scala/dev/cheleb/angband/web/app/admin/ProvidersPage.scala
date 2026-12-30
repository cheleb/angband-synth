package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages

/**
 * Where the organizations' own Claude and Gemini access comes from, for the
 * admins: the Anthropic organizations and the Google Cloud projects. A GitHub
 * organization is linked to one on `OrganizationsPage`.
 */
object ProvidersPage:

  def apply(): HtmlElement =
    OrganizationsPage.page("AI providers", Pages.aiProviders)(div(AnthropicSection(), GoogleSection()))
