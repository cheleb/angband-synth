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
        Pages.admin         -> "Overview",
        Pages.users         -> "People",
        Pages.organizations -> "Organizations",
        Pages.aiProviders   -> "AI providers",
        Pages.agentImages   -> "Images",
        Pages.agentProfiles -> "Profiles"
      ).map((page, name) => a(href := s"/$page", name, if page == current then aria.current := "page" else emptyMod))
    )
