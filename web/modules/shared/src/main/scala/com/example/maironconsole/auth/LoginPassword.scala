package com.example.maironconsole.auth

import com.example.maironconsole.user.Password
import sttp.tapir.Schema
import zio.json.JsonCodec

final case class LoginPassword(login: String, password: Password) derives JsonCodec, Schema:
  def isIncomplete: Boolean = login.isBlank || password.isBlank
