package com.example.maironconsole.app

import dev.cheleb.scalamigen.*
import dev.cheleb.scalamigen.webawesome.WebAwesomeWidgetFactory
import dev.cheleb.ziotapir.laminar.*
import com.example.maironconsole.auth.UserToken
import com.example.maironconsole.user.Password

given WidgetFactory = WebAwesomeWidgetFactory

given Form[Password] = secretForm(Password(_))

/**
 * The logged-in user, persisted in local storage.
 */
given session: LaminarSession[UserToken] = LaminarSessionLive[UserToken]
