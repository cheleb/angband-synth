package com.example.maironconsole.user

import dev.cheleb.ziotapir.server.SecuredBaseController
import com.example.maironconsole.auth.*
import com.example.maironconsole.domain.user.*
import sttp.capabilities.zio.ZioStreams
import sttp.tapir.server.ServerEndpoint
import sttp.tapir.ztapir.*
import zio.*

class UserController private (userService: UserService, jwtService: JWTService)
    extends SecuredBaseController[String, UserID, ZioStreams](jwtService.verifyToken):

  private val create: ServerEndpoint[Any, Task] = UserEndpoint.create.zServerLogic: signup =>
    userService.register(signup).map(toView)

  private val login: ServerEndpoint[Any, Task] = UserEndpoint.login.zServerLogic: credentials =>
    for
      user  <- userService.login(credentials.login, credentials.password)
      token <- jwtService.createToken(user)
    yield token

  private val profile: ServerEndpoint[Any, Task] = UserEndpoint.profile.zServerAuthenticatedLogic: userId =>
    _ => userService.getProfile(userId).map(toView)

  override val routes: List[ServerEndpoint[Any, Task]] = List(create, login, profile)

  private def toView(user: User): UserView =
    UserView(user.id, user.firstname, user.lastname, user.email, user.creationDate)

object UserController:
  def makeZIO: URIO[UserService & JWTService, UserController] =
    for
      userService <- ZIO.service[UserService]
      jwtService  <- ZIO.service[JWTService]
    yield new UserController(userService, jwtService)
