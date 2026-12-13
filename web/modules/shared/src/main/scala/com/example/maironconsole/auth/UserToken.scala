package com.example.maironconsole.auth

import dev.cheleb.ziojwt.WithToken
import com.example.maironconsole.domain.user.User
import com.example.maironconsole.user.UserView.given
import sttp.tapir.Schema
import zio.json.*

final case class UserToken(
  id: User.Id,
  email: String,
  token: String,
  expiration: Option[Long]
) extends WithToken derives JsonCodec, Schema
