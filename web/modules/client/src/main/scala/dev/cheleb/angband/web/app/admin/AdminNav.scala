package dev.cheleb.angband.web.app.admin

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.Pages

/**
 * The admins' pages, side by side: *Admin* in the header leads here.
 */
object AdminNav:

  def apply(current: String): HtmlElement =
    navTag(
      cls        := "admin-nav",
      aria.label := "Admin",
      List(
        Pages.users         -> "Users",
        Pages.agentProfiles -> "Profiles",
        Pages.organizations -> "Organizations",
        Pages.anthropic     -> "Anthropic",
        Pages.google        -> "Google",
        Pages.requests      -> "Who asks to join"
      ).map((page, name) => a(href := s"/$page", name, if page == current then aria.current := "page" else emptyMod))
    )
